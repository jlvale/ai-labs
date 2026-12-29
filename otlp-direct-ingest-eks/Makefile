SHELL := /bin/bash
.DEFAULT_GOAL := help

# ---- Settings (override on the command line: make deploy DD_SITE=datadoghq.eu) -------------
# AWS_PROFILE is taken from your environment (any profile the Terraform AWS provider can use).
REGION      ?= us-east-1
CLUSTER     ?= otlp-direct-eks
OWNER       ?= $(shell git config user.email 2>/dev/null || echo otlp-direct-ingest-lab)
# Empty = the region's current default EKS version, looked up at plan time.
EKS_VERSION ?=
DD_SITE     ?= datadoghq.com
DEPLOY_ENV  ?= otlp-lab
# Optional 1Password reference for the API key, e.g. "op://<vault>/<item>/<field>".
DD_API_KEY_OP_REF ?=

NS := otlp-lab
TF := terraform -chdir=terraform
EKS_VERSION_RESOLVED = $(or $(EKS_VERSION),$(shell aws eks describe-cluster-versions --region $(REGION) \
                         --default-only --query 'clusterVersions[0].clusterVersion' --output text))
TFVARS = -var region=$(REGION) -var cluster_name=$(CLUSTER) -var owner=$(OWNER) \
         -var eks_version=$(EKS_VERSION_RESOLVED)
APP_HOST = $(if $(filter datadoghq.com,$(DD_SITE)),app.datadoghq.com,$(if $(filter datadoghq.eu,$(DD_SITE)),app.datadoghq.eu,$(DD_SITE)))

.PHONY: help preflight plan apply kubeconfig secret check-secret deploy probe smoke status logs \
        links undeploy destroy-plan destroy

help:             ## List targets
	@grep -E '^[a-z-]+:.*## ' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  \033[36m%-13s\033[0m %s\n", $$1, $$2}'

preflight:        ## Check local tools and AWS identity (Docker is NOT needed)
	@for t in terraform aws kubectl; do command -v $$t >/dev/null || { echo "missing: $$t"; exit 1; }; done
	@aws sts get-caller-identity --query Arn --output text

plan:             ## Terraform plan: VPC + EKS (Graviton nodes). Review before apply.
	$(TF) init -input=false
	$(TF) plan -input=false $(TFVARS) -out=tfplan

apply:            ## Apply the saved plan (~15 min)
	$(TF) apply -input=false tfplan

kubeconfig:       ## Point kubectl at the new cluster
	aws eks update-kubeconfig --region $(REGION) --name $(CLUSTER) --alias $(CLUSTER)

secret:           ## Create/replace the datadog-otlp Secret (key never echoed, logged or written to disk)
	@kubectl get ns $(NS) >/dev/null 2>&1 || kubectl create ns $(NS)
	@if [ -n "$(DD_API_KEY_OP_REF)" ]; then op read "$(DD_API_KEY_OP_REF)"; \
	 else read -r -s -p "Datadog API key: " K; echo >&2; printf %s "$$K"; fi \
	  | kubectl -n $(NS) create secret generic datadog-otlp --from-file=api-key=/dev/stdin \
	      --dry-run=client -o yaml | kubectl apply -f -

check-secret:     ## Show the stored key's length without printing it (expect 32)
	@kubectl -n $(NS) get secret datadog-otlp -o jsonpath='{.data.api-key}' | base64 -d | wc -c

deploy:           ## Ship sources as ConfigMaps; pods build Go / npm install in initContainers (~2 min)
	@printf 'DD_SITE=%s\nDEPLOY_ENV=%s\nCLUSTER_NAME=%s\n' $(DD_SITE) $(DEPLOY_ENV) $(CLUSTER) > lab.env
	kubectl apply -k .
	kubectl -n $(NS) rollout status deploy/inventory-go deploy/checkout-node --timeout=420s

probe:            ## POST an empty OTLP payload with the pod's key: 200 = key+site OK, 403 = wrong key/site
	@kubectl -n $(NS) exec -i deploy/checkout-node -c app -- node - < scripts/probe-intake.js

smoke:            ## One request through Node -> Go from inside the cluster
	kubectl -n $(NS) exec deploy/loadgen -- curl -s "http://checkout-node:3000/checkout?sku=sku-coffee&qty=1"; echo

status:           ## Pods in the lab namespace
	kubectl -n $(NS) get pods -o wide

logs:             ## Recent app logs + loadgen status-code histogram
	kubectl -n $(NS) logs deploy/checkout-node -c app --tail=20
	kubectl -n $(NS) logs deploy/inventory-go -c app --tail=20
	kubectl -n $(NS) logs deploy/loadgen --tail=60 | awk '{print $$1}' | sort | uniq -c

links:            ## Datadog URLs for this lab
	@echo "Services:    https://$(APP_HOST)/apm/services?env=$(DEPLOY_ENV)"
	@echo "Traces:      https://$(APP_HOST)/apm/traces?query=env%3A$(DEPLOY_ENV)"
	@echo "Service map: https://$(APP_HOST)/apm/map?env=$(DEPLOY_ENV)"

undeploy:         ## Remove only the Kubernetes objects (use this on a cluster you did not create here)
	kubectl delete ns $(NS) --wait=true --timeout=180s

destroy-plan:     ## Remove the namespace, then plan the AWS teardown (review before destroy)
	-kubectl delete ns $(NS) --wait=true --timeout=180s
	$(TF) plan -destroy -input=false $(TFVARS) -out=destroy.tfplan

destroy:          ## Apply the saved destroy plan
	$(TF) apply -input=false destroy.tfplan
