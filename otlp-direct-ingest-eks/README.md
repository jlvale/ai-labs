# OTLP Direct Ingest Lab: Go + Node.js on EKS, no Agent, no Collector

A reproducible lab where two services, instrumented with the **OpenTelemetry SDK**, send traces
**straight to the Datadog OTLP traces intake** (`https://otlp.<DD_SITE>/v1/traces`). Nothing runs on
the nodes or in the cluster besides the apps: no Datadog Agent, no OpenTelemetry Collector, no DaemonSet.

Use it to demo, validate or troubleshoot the
[OTLP Traces Intake Endpoint](https://docs.datadoghq.com/opentelemetry/setup/otlp_ingest/traces/)
for customers who **cannot install agents or change infrastructure** and can only change application
code and Deployment env vars.

- **Time to first trace:** about 20 min on a new EKS cluster (most of it is `terraform apply`), or about 3 min on an existing cluster.
- **Cost:** about US$0.25/h on AWS (EKS control plane, 2× `t4g.medium`, 1 NAT gateway). Tear it down when you finish.
- **Docker:** not needed. App source ships as ConfigMaps and each pod compiles it at start.

---

## Contents

1. [Architecture](#1-architecture)
2. [Repository layout](#2-repository-layout)
3. [Prerequisites](#3-prerequisites)
4. [Quickstart](#4-quickstart)
5. [Step-by-step guide](#5-step-by-step-guide)
6. [How the instrumentation works](#6-how-the-instrumentation-works)
7. [Customizing the lab](#7-customizing-the-lab)
8. [Applying this to a customer's services](#8-applying-this-to-a-customers-services)
9. [Intake facts and limitations to tell the customer](#9-intake-facts-and-limitations-to-tell-the-customer)
10. [Troubleshooting](#10-troubleshooting)
11. [Teardown](#11-teardown)
12. [References](#12-references)

---

## 1. Architecture

```
                         ┌──────────────────────── EKS cluster · namespace otlp-lab ───────────────────────┐
                         │                                                                                 │
  loadgen (curl, ~2 rps) ──► checkout-node (Express, :3000) ──► inventory-go (net/http, :8080) ──► "postgres"
                         │        │  GET /checkout                │  GET /inventory/{sku}           (fake client
                         │        │                               │  POST /reserve                   span, 3% errors)
                         │        │  W3C traceparent propagation ─┘                                        │
                         └────────┼───────────────────────────────┼────────────────────────────────────────┘
                                  │  OTLP http/protobuf over HTTPS │
                                  └───────────────┬────────────────┘
                                                  ▼
                              https://otlp.<DD_SITE>/v1/traces
                              headers: dd-api-key, compute_stats: true, dd-otel-span-mapping
                                                  ▼
                                           Datadog APM
```

Each `/checkout` request produces **one distributed trace** that crosses both languages:

```
checkout-node  GET /checkout                       (server span, auto-instrumented)
├─ checkout-node  GET  → inventory-go              (fetch/undici client span)
│  └─ inventory-go  GET /inventory/{sku}           (otelhttp server span)
│     └─ inventory-go  postgres.query              (manual client span → inferred "inventory-db")
├─ checkout-node  checkout.calculate_total         (manual span)
└─ checkout-node  POST → inventory-go
   └─ inventory-go  POST /reserve
      └─ inventory-go  inventory.reserve           (manual span, "out_of_stock" event)
         └─ inventory-go  postgres.query
```

The loadgen mixes SKUs and quantities on purpose, so you see a realistic spread of results:

| Status | Why |
|---|---|
| `200` | Normal checkout |
| `409` | Out of stock (random stock is less than the requested quantity) |
| `502` | Injected `connection reset by peer` in the fake DB span (~3% per query) |

---

## 2. Repository layout

| Path | What it is |
|---|---|
| `apps/inventory-go/main.go` | Go service. `initTracer` configures `otlptracehttp` exactly as the Datadog docs show. `lookupStock` creates the fake DB client span. |
| `apps/checkout-node/tracing.js` | Node SDK bootstrap (`--require ./tracing.js`) with `exporter-trace-otlp-proto` and auto-instrumentations. |
| `apps/checkout-node/server.js` | Express app. `/checkout` calls Go twice and adds a manual span. |
| `k8s/*.yaml` | Namespace, the two Deployments and Services, and the loadgen. Hardened pods: non-root, read-only root filesystem, all capabilities dropped. |
| `kustomization.yaml` | Generates the `otel-common` ConfigMap (site, env, span mapping) and the source-code ConfigMaps. The hash suffix rolls the pods on every change. |
| `scripts/probe-intake.js` | Runs inside a pod and POSTs an empty OTLP payload with the pod's own key, to test key, site and egress. |
| `terraform/` | Optional. VPC (2 AZs, single NAT) and EKS with a managed Graviton node group, using the community `terraform-aws-modules`. |
| `Makefile` | Every step in this guide. Run `make help`. |

---

## 3. Prerequisites

### Local tools

| Tool | Needed for | Notes |
|---|---|---|
| `kubectl` ≥ 1.27 | Always | Includes `kustomize` (`kubectl apply -k`). |
| `make`, `bash` | Always | Preinstalled on macOS and Linux. |
| `terraform` ≥ 1.6 | New EKS only | |
| AWS CLI v2 | New EKS only | Needs `aws eks describe-cluster-versions`, so use a recent v2. |
| 1Password CLI (`op`) | Optional | Lets `make secret` read the key from 1Password. |

You do **not** need Docker, Go or Node.js on your laptop.

### Datadog

- An **API key** (not an application key) for the org where you want the traces. Prefer a dedicated
  key for the lab, so you can revoke it when you finish.
- The org's **site**:

  | Site | `DD_SITE` | Traces endpoint |
  |---|---|---|
  | US1 | `datadoghq.com` | `https://otlp.datadoghq.com/v1/traces` |
  | US3 | `us3.datadoghq.com` | `https://otlp.us3.datadoghq.com/v1/traces` |
  | US5 | `us5.datadoghq.com` | `https://otlp.us5.datadoghq.com/v1/traces` |
  | EU1 | `datadoghq.eu` | `https://otlp.datadoghq.eu/v1/traces` |
  | AP1 | `ap1.datadoghq.com` | `https://otlp.ap1.datadoghq.com/v1/traces` |
  | AP2 | `ap2.datadoghq.com` | `https://otlp.ap2.datadoghq.com/v1/traces` |

  The pattern is always `https://otlp.<DD_SITE>/v1/traces`. Check the docs for sites not listed here.

### AWS (new EKS only)

- An AWS account or sandbox where you can create a VPC, NAT gateway, EKS cluster, IAM roles and EC2 instances.
- Quota headroom for one more VPC, one Elastic IP and 2 vCPU-class instances in the region.

### Network

- Egress **TCP 443** from the pods to `otlp.<DD_SITE>`. The Terraform setup provides this through the NAT gateway.
- The pods also download Go modules and npm packages at start, so they need egress to
  `proxy.golang.org` and `registry.npmjs.org`. They also pull public images from Docker Hub and `gcr.io`.

---

## 4. Quickstart

```sh
# copy the lab out of the repo first (see 5.1), then:
cd ~/otlp-direct-ingest-lab

export AWS_PROFILE=<a profile Terraform can use>   # see 5.2 if you use `aws login`
make preflight
make plan                 # review the plan: about 58 resources to add, 0 to change, 0 to destroy
make apply                # about 15 min
make kubeconfig

make secret               # hidden prompt for the Datadog API key
make deploy DD_SITE=datadoghq.com DEPLOY_ENV=otlp-lab-$USER
make probe                # expect: OTLP intake: 200 {}
make smoke                # expect: {"sku":"sku-coffee","qty":1,"total":9.9,"reserved":1}
make links DD_SITE=datadoghq.com DEPLOY_ENV=otlp-lab-$USER

# when you are done
make destroy-plan && make destroy
```

Already have a cluster (EKS, GKE, AKS, kind, k3d…)? Skip `plan`, `apply` and `kubeconfig`, point
`kubectl` at it, and start at `make secret`. See [5.3B](#option-b--use-an-existing-cluster).

---

## 5. Step-by-step guide

### 5.1 Get the code

Copy the lab **out** of the repo before you run it. Terraform state, plans and `lab.env` are
created next to the `Makefile`. They are git-ignored, but it is safer to keep them out of a checkout you push from.

```sh
git clone https://github.com/jlvale/ai-labs.git
cp -R ai-labs/otlp-direct-ingest-eks ~/otlp-direct-ingest-lab
cd ~/otlp-direct-ingest-lab
make help
```

### 5.2 Authenticate to AWS (new EKS only)

Use any credential source that the **Terraform AWS provider** understands (SSO profile, access keys,
`credential_process`…), then export it:

```sh
aws sso login --profile <profile>     # or however your org issues credentials
export AWS_PROFILE=<profile>
make preflight                        # prints the caller ARN
```

> **Gotcha with `aws login` profiles.** Profiles created by the newer `aws login` command use a
> `login_session` that the Terraform AWS provider v5 cannot read. Terraform then fails with
> `No valid credential sources found`. The fix is to add a **new** wrapper profile to
> `~/.aws/config` (leave your existing profile untouched) and use that one:
>
> ```ini
> [profile otlp-lab]
> region = us-east-1
> credential_process = aws configure export-credentials --profile <your-login-profile> --format process
> ```
>
> ```sh
> export AWS_PROFILE=otlp-lab
> ```

### 5.3 Get a cluster

#### Option A: create EKS with Terraform

```sh
make plan REGION=us-east-1            # optional: CLUSTER=<name> EKS_VERSION=<x.yy> OWNER=<you@datadoghq.com>
```

What the plan creates:

- **VPC** `10.52.0.0/16` in 2 AZs, with private and public subnets, **one** NAT gateway, and the ELB subnet tags.
- **EKS** control plane at the region's **default** version (looked up with
  `aws eks describe-cluster-versions --default-only`, or pinned with `EKS_VERSION`). It has a public
  endpoint and gives cluster-admin to the identity that creates it.
- **Add-ons:** `coredns`, `kube-proxy`, `vpc-cni`, `eks-pod-identity-agent`.
- **Managed node group:** `AL2023_ARM_64_STANDARD`, `t4g.medium` × 2 (min 1, max 3).
- **Tags** on every resource: `Project`, `Environment=lab`, `ManagedBy=terraform`, and `Owner`
  (defaults to your `git config user.email`).

Check that the plan only **adds** resources (about 58, with 0 to change and 0 to destroy), then:

```sh
make apply          # about 15 min
make kubeconfig     # adds and selects the context "otlp-direct-eks"
kubectl get nodes   # 2 nodes Ready
```

Use a different `CLUSTER` name if a teammate shares the same account and region. The VPC CIDR can
stay the same, because each VPC is separate.

#### Option B: use an existing cluster

```sh
kubectl config current-context   # make sure this is the right cluster!
```

Requirements: about 1 vCPU and 2 GiB of allocatable memory during the first rollout (the in-pod builds
are the heaviest part), and the egress listed in [§3](#network). Any architecture works, because every
image is multi-arch. Pass `CLUSTER=<name>` to `make deploy` so that `k8s.cluster.name` is right.

### 5.4 Store the Datadog API key in a Secret

The key is stored **only** in the Kubernetes Secret `otlp-lab/datadog-otlp` (key `api-key`). It is
never written to disk, never in argv, and never in the repo.

```sh
make secret                                                   # hidden prompt (needs a real terminal)
# or, with 1Password:
make secret DD_API_KEY_OP_REF="op://<vault>/<item>/<field>"

make check-secret                                             # prints 32 (the key length), not the key
```

Run it again whenever you want to rotate the key, then `kubectl -n otlp-lab rollout restart deploy`.

> In a real customer environment, use their secret manager (AWS Secrets Manager or SSM with External
> Secrets Operator, the Secrets Store CSI driver, Vault…). The only contract is that the app container
> gets an env var `DD_API_KEY`.

### 5.5 Deploy the apps

```sh
make deploy DD_SITE=datadoghq.com DEPLOY_ENV=otlp-lab-$USER   # CLUSTER=<name> if not the default
```

What happens:

1. `make` writes `lab.env` (`DD_SITE`, `DEPLOY_ENV`, `CLUSTER_NAME`). Kustomize turns it into the `otel-common` ConfigMap.
2. `kubectl apply -k .` creates the namespace, the ConfigMaps with the **source code**, the Deployments, the Services and the loadgen.
3. **inventory-go:** the `golang:1.25-alpine` initContainer runs `go mod tidy && go build`. The binary goes into an `emptyDir`, and the app runs on `distroless/static:nonroot`.
4. **checkout-node:** the `node:22-alpine` initContainer runs `npm install`, then the app starts with `node --require ./tracing.js server.js`.
5. `make` waits for both rollouts. The first one takes about 2 min.

```sh
make status
# NAME                             READY   STATUS
# checkout-node-xxxxx-aaaaa        1/1     Running   (×2)
# inventory-go-xxxxx-bbbbb         1/1     Running   (×2)
# loadgen-xxxxx-ccccc              1/1     Running
```

Tip: use a personal `DEPLOY_ENV` (e.g. `otlp-lab-<you>`) when several people send to the same Datadog org.
That way each person can filter for their own services.

### 5.6 Verify, in this order

**1. Intake reachability and key (from inside the cluster):**

```sh
make probe
# OTLP intake: 200 {}                                                    ← key valid for DD_SITE, egress OK
# OTLP intake: 403 {"errors":["Forbidden","API key is missing or invalid"]}  ← wrong key, or key from another site
```

**2. End-to-end request Node → Go:**

```sh
make smoke
# {"sku":"sku-coffee","qty":1,"total":9.9,"reserved":1}
```

(A `409`/`out of stock` or `inventory unavailable` reply is also a valid result. Run it again.)

**3. Steady traffic:**

```sh
make logs
#   55 200
#    1 409
#    4 502      ← expected mix; it is all 502s or 000s that would be a problem
```

**4. In Datadog** (`make links` prints the URLs for your site and env):

| Where | What you should see |
|---|---|
| **APM → Software Catalog / Services**, `env:<DEPLOY_ENV>` | `checkout-node` and `inventory-go`, plus the inferred `inventory-db` |
| **Service page** | Requests, errors and latency charts. These exist **only** because of `compute_stats: true`. |
| **APM → Traces** `env:<DEPLOY_ENV>` | Traces with spans from both services. Open one and compare it with the tree in [§1](#1-architecture). |
| **Span tags** | `k8s.pod.name`, `k8s.node.name`, `k8s.cluster.name`, `service.version:1.0.0`, `app.sku`, `app.qty` |
| **Service Map** | `checkout-node → inventory-go → inventory-db` |
| **Error spans** | `postgres.query` with `connection reset by peer` and the recorded exception |

> The first time, services can take **a few minutes** to appear. If `make probe` returns 200, wait
> about 5 min before you start debugging.

---

## 6. How the instrumentation works

### 6.1 The exporter (the only Datadog-specific part)

**Go** (`apps/inventory-go/main.go`):

```go
exporter, err := otlptracehttp.New(ctx,
    otlptracehttp.WithEndpoint("otlp."+getenv("DD_SITE", "datadoghq.com")),
    otlptracehttp.WithURLPath("/v1/traces"),
    otlptracehttp.WithHeaders(map[string]string{
        "dd-api-key":           os.Getenv("DD_API_KEY"),
        "dd-otel-span-mapping": getenv("DD_OTEL_SPAN_MAPPING", `{"span_name_as_resource_name":true}`),
        "compute_stats":        "true",
    }),
)
```

**Node.js** (`apps/checkout-node/tracing.js`):

```js
const exporter = new OTLPTraceExporter({            // @opentelemetry/exporter-trace-otlp-proto
  url: `https://otlp.${site}/v1/traces`,
  headers: {
    'dd-api-key': process.env.DD_API_KEY,
    'dd-otel-span-mapping': process.env.DD_OTEL_SPAN_MAPPING || '{"span_name_as_resource_name":true}',
    'compute_stats': 'true',
  },
});
```

Everything else is plain OpenTelemetry: a `BatchSpanProcessor`, W3C TraceContext and Baggage
propagation, `otelhttp` / auto-instrumentations, and graceful `Shutdown()` on SIGTERM so that
buffered spans are flushed when a pod stops.

### 6.2 Headers

| Header | Required | Effect |
|---|---|---|
| `dd-api-key` | **Yes** | Authenticates the payload and selects the org. |
| `compute_stats: true` | Strongly recommended | The intake computes APM trace metrics (hits, errors, latency). **Without it, service pages have no metrics.** |
| `dd-otel-span-mapping` | Optional | JSON with mapping options, e.g. `{"span_name_as_resource_name":true}`. |

### 6.3 Resource attributes → Datadog tags

Set in each Deployment via `OTEL_SERVICE_NAME` and `OTEL_RESOURCE_ATTRIBUTES`. Pod, namespace and
node names come from the Downward API:

| OpenTelemetry attribute | Datadog |
|---|---|
| `service.name` (`OTEL_SERVICE_NAME`) | `service` |
| `deployment.environment.name` (plus legacy `deployment.environment`) | `env` |
| `service.version` | `version` (enables deployment tracking) |
| `k8s.cluster.name`, `k8s.namespace.name`, `k8s.pod.name`, `k8s.node.name`, `k8s.deployment.name` | Infrastructure context tags. Without an Agent, **this is the only source of infrastructure context.** |

### 6.4 Why the pods build their own code

There is no Docker build and no registry, so the lab works on any laptop and any cluster. Kustomize
packs `apps/**` into ConfigMaps, the initContainers compile or install into an `emptyDir`, and the
ConfigMap name hash rolls the Deployments whenever code or settings change.

Trade-off: `go mod tidy` and `npm install` resolve the **latest** OpenTelemetry releases at pod start.
The lab therefore always uses current SDKs, but an upstream release could break a rebuild. To pin
versions, add `require` lines to `go.mod` and exact versions to `package.json`.

> This pattern is for a lab only. In production, the customer bakes the SDK into their normal image build.

---

## 7. Customizing the lab

| Change | How |
|---|---|
| Datadog site / env / cluster label | `make deploy DD_SITE=datadoghq.eu DEPLOY_ENV=<env> CLUSTER=<name>` |
| Span mapping | Edit the `DD_OTEL_SPAN_MAPPING` literal in `kustomization.yaml`, then run `make deploy`. Try `{"span_name_as_resource_name":false}` to compare operation names with an Agent setup. |
| Head sampling | Add `OTEL_TRACES_SAMPLER=parentbased_traceidratio` and `OTEL_TRACES_SAMPLER_ARG=0.25` to both Deployments' `env`, then `make deploy`. APM metrics then reflect only the sampled 25% (see §9). |
| App code | Edit `apps/**`, then run `make deploy`. No image build. |
| Exporter debug logs | `kubectl -n otlp-lab set env deploy/checkout-node OTEL_LOG_LEVEL=debug` (revert with `OTEL_LOG_LEVEL-`) |
| Region / node size / count | `make plan REGION=eu-west-1`. For the node type and count, change `node_instance_type` and `node_desired_size` in `terraform/variables.tf`. |

---

## 8. Applying this to a customer's services

The checklist for each service is the same as in the lab:

1. Add the OTel SDK, an OTLP **HTTP** trace exporter (protobuf or JSON; **not gRPC**) and the
   framework instrumentations.
2. Point the exporter at `https://otlp.<DD_SITE>/v1/traces` with the `dd-api-key` and
   `compute_stats: true` headers.
3. Set `OTEL_SERVICE_NAME` and `OTEL_RESOURCE_ATTRIBUTES` (env, version, k8s.*) in the Deployment.
4. Inject `DD_API_KEY` from a Secret.
5. Make sure outbound calls use the **incoming request's context** (`r.Context()` in Go, active
   context in Node), otherwise downstream spans start new traces.
6. Flush the tracer provider on shutdown.
7. Allow egress 443 to `otlp.<DD_SITE>`.

### Java (not in the lab, but customers often ask)

The OpenTelemetry **Java agent** is a JAR that runs inside the app's JVM (`-javaagent`). It is not an
infrastructure agent, so it fits the "no agents" constraint. Bake it into the image and configure it
only with env vars:

```yaml
env:
  - name: DD_API_KEY
    valueFrom: { secretKeyRef: { name: datadog-otlp, key: api-key } }
  - name: JAVA_TOOL_OPTIONS
    value: -javaagent:/otel/opentelemetry-javaagent.jar
  - name: OTEL_SERVICE_NAME
    value: my-service
  - name: OTEL_EXPORTER_OTLP_TRACES_PROTOCOL
    value: http/protobuf
  - name: OTEL_EXPORTER_OTLP_TRACES_ENDPOINT
    value: https://otlp.datadoghq.com/v1/traces
  - name: OTEL_EXPORTER_OTLP_TRACES_HEADERS
    value: dd-api-key=$(DD_API_KEY),compute_stats=true     # DD_API_KEY must be defined above
  - name: OTEL_METRICS_EXPORTER
    value: none          # otherwise the agent tries to send metrics and logs to localhost:4318
  - name: OTEL_LOGS_EXPORTER
    value: none
```

The same env vars work with the OpenTelemetry Spring Boot starter. The Node.js zero-code setup
(`--require @opentelemetry/auto-instrumentations-node/register`) uses them too.

---

## 9. Intake facts and limitations to tell the customer

- **Protocol:** OTLP over HTTP only (`http/protobuf` or `http/json`). **gRPC is not supported.**
- **Payload:** max 15 MiB uncompressed per request. A `413` means the batch is too big, so lower
  `OTEL_BSP_MAX_EXPORT_BATCH_SIZE` (default 512).
- **Resource names:** the intake defaults to `span_name_as_resource_name: true`, so resource and
  operation names can differ from Agent or Collector setups. Send `{"span_name_as_resource_name":false}`
  to match them.
- **Trace metrics** are computed on what **arrives**, i.e. **after** SDK head sampling. Keep this in
  mind for dashboards and monitors.
- **Billing:** every span that reaches the intake counts as ingested. Head sampling at the entry
  service (`parentbased_*`) is the main volume lever.
- **No Agent means:** no host or container metrics correlation beyond resource attributes, and no
  Agent-dependent features (Remote Configuration, Continuous Profiler, App & API Protection, Dynamic
  Instrumentation). If they need those later, the path is the Agent or DDOT Collector.
- **Interop:** services instrumented with Datadog tracing libraries accept W3C `traceparent` by
  default, so traces continue across OTel and `dd-trace` services.

---

## 10. Troubleshooting

| Symptom | Cause / fix |
|---|---|
| Terraform: `No valid credential sources found` | The profile comes from `aws login`. Use the `credential_process` wrapper profile from [5.2](#52-authenticate-to-aws-new-eks-only). |
| `make plan` fails on `describe-cluster-versions` | The AWS CLI is too old, or you lack the permission. Pass `EKS_VERSION=1.xx` explicitly. |
| Pods stuck in `Init:0/1` for a long time | The in-pod build is slow on small nodes, or the pods have no egress to the Go proxy or npm registry. Check with `kubectl -n otlp-lab logs deploy/inventory-go -c build` (or `deploy/checkout-node -c install`). |
| `Init:CrashLoopBackOff`, `cp: can't create …: Permission denied` | Happens if you change `workingDir` to a subdirectory that does not exist yet: the kubelet creates it owned by root. Keep the `mkdir` inside `/tmp` as the manifests do. |
| `CreateContainerConfigError` | The `datadog-otlp` Secret is missing. Run `make secret`. |
| `make probe` → `403` | The key is wrong, or it belongs to a different site than `DD_SITE`. |
| `make probe` → `unreachable` | No egress to `otlp.<DD_SITE>:443` (NetworkPolicy, firewall, proxy, missing NAT). |
| Probe returns 200, but no services after 5+ min | Check the `env` filter in the UI (it must equal `DEPLOY_ENV`), and that you are logged into **the org that owns the key**. Turn on `OTEL_LOG_LEVEL=debug` to see export errors. |
| Services appear but have **no request/error/latency metrics** | The `compute_stats: true` header is missing. |
| Spaces inside `OTEL_RESOURCE_ATTRIBUTES` values | YAML `>-` folding joins multiple lines with spaces. Keep the value on one line (as the manifests do), or use a double-quoted scalar with `\` continuations. |
| Go logs `traces export: failed … 202 Accepted` | Older Go exporter versions treat a non-200 2xx response as an error. It is harmless: the spans were accepted. |
| `413 Request Entity Too Large` | Reduce the batch size (§9). |
| Docker Desktop asks for sign-in or org membership | Not relevant here. The lab never builds images locally. |

Useful commands:

```sh
kubectl -n otlp-lab get events --sort-by=.lastTimestamp | tail -20
kubectl -n otlp-lab describe pod -l app=inventory-go
kubectl -n otlp-lab logs deploy/inventory-go -c build      # Go build output
kubectl -n otlp-lab logs deploy/checkout-node -c install   # npm install output
```

---

## 11. Teardown

**Terraform-created cluster:**

```sh
make destroy-plan   # deletes the namespace, then plans the teardown
                    # check that it ONLY destroys this lab's resources (about 58) and adds nothing
make destroy
```

**Existing cluster:**

```sh
make undeploy       # deletes namespace otlp-lab only
```

Then **revoke the lab API key** in Datadog (Organization Settings → API Keys) if you made a dedicated one.

Keep the `terraform/terraform.tfstate*` files until the destroy is done: they are the only record of
what was created. They are git-ignored, so **never commit them**.

---

## 12. References

- [OTLP Traces Intake Endpoint (Datadog docs)](https://docs.datadoghq.com/opentelemetry/setup/otlp_ingest/traces/)
- [OpenTelemetry in Datadog: overview of setup options](https://docs.datadoghq.com/opentelemetry/)
- [OpenTelemetry semantic conventions → Datadog mapping](https://docs.datadoghq.com/opentelemetry/mapping/)
- [OTel Go: `otlptracehttp`](https://pkg.go.dev/go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp)
- [OTel JS: `@opentelemetry/exporter-trace-otlp-proto`](https://www.npmjs.com/package/@opentelemetry/exporter-trace-otlp-proto)
- [OTel SDK environment variables](https://opentelemetry.io/docs/specs/otel/configuration/sdk-environment-variables/)
- [OpenTelemetry Java agent](https://opentelemetry.io/docs/zero-code/java/agent/)

---

**Tested on:** EKS 1.36, us-east-1, 2× `t4g.medium`, Datadog US1. The full run gave all pods Running,
probe `200`, traces and service metrics in APM, and a clean teardown of 58 resources. The
parameterized Makefile (site, env, cluster, owner and EKS-version variables) has been checked with
`terraform validate`, `kubectl kustomize` and `make -n`. If you hit something new, open an issue or PR in this repo.
