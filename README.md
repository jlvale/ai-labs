# ai-labs

Hands-on, reproducible labs for observability and AI tooling. Each lab sits in its own folder and is
self-contained: infrastructure as code, app source, a `Makefile` that runs every step, and a README
with the full implementation guide.

## Labs

| Lab | What it shows | Stack | Est. cost |
|---|---|---|---|
| [`otlp-direct-ingest-eks`](otlp-direct-ingest-eks/) | Go and Node.js services, instrumented with the OpenTelemetry SDK, send traces **straight to the Datadog OTLP traces intake**. No Datadog Agent, no OpenTelemetry Collector. | EKS (Terraform) or any Kubernetes cluster, OpenTelemetry Go and JS SDKs, Datadog APM | ~US$0.25/h on AWS |

## Conventions

- **One folder per lab.** Start with that lab's `README.md`, then run `make help`.
- **No secrets in the repo.** API keys go into Kubernetes Secrets or your own secret manager at run
  time. State files, plans, logs and generated env files are git-ignored.
- **Plan before apply.** Labs that create cloud resources run `terraform plan` first, so you can
  review it before anything is created. Teardown is planned the same way.
- **Clean up when you finish.** Every lab has a teardown section. Cloud resources cost money while they run.

## Disclaimer

These are personal lab environments for learning and demos, not production-ready reference
architectures. Review what a lab creates in your account before you apply it.
