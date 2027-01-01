# Local kind cluster for the e2e tests. Its kubeconfig stays in .e2e/, so your
# own kubeconfig and current context are never changed.
KIND_CLUSTER := knot-demux-e2e
KIND_KUBECONFIG := $(CURDIR)/.e2e/kubeconfig

export E2E_CONTEXT E2E_REGISTRY E2E_KEEP

.PHONY: help generate web build test test-go test-web test-e2e-script lint e2e e2e-local e2e-cluster e2e-cluster-delete

help: ## Show the available targets
	@grep -E '^[a-z0-9-]+:.*##' $(MAKEFILE_LIST) | sed -E 's/:.*## /\t/' | expand -t 22

web/node_modules: web/package.json web/package-lock.json
	cd web && npm ci --no-fund --no-audit
	@touch $@

generate: web/node_modules ## Regenerate code from the API spec and the SQL queries
	go generate ./...
	cd web && npm run generate

web: web/node_modules ## Build the frontend into web/dist
	cd web && npm run build

build: web ## Build bin/knot-demux with the frontend inside
	go build -o bin/knot-demux ./cmd/knot-demux

test: test-go test-web test-e2e-script ## Run all tests that need no cluster (use -j)

test-go: ## Run the server tests against a real Postgres (needs Docker)
	go test -race ./...

test-web: web/node_modules ## Run the frontend tests
	cd web && npm test

test-e2e-script: ## Check that the e2e harness refuses unnamed clusters
	e2e/run_test.sh

lint: ## Run the Go linters
	golangci-lint run ./...

e2e: ## Run the e2e tests in the cluster named by E2E_CONTEXT
	e2e/run.sh

e2e-local: e2e-cluster ## Run the e2e tests in a local kind cluster
	KUBECONFIG=$(KIND_KUBECONFIG) E2E_CONTEXT=kind-$(KIND_CLUSTER) e2e/run.sh

e2e-cluster: ## Create the local kind cluster if it is missing
	@mkdir -p .e2e
	@kind get clusters 2>/dev/null | grep -x $(KIND_CLUSTER) >/dev/null || \
		kind create cluster --name $(KIND_CLUSTER) --kubeconfig $(KIND_KUBECONFIG) --wait 90s

e2e-cluster-delete: ## Delete the local kind cluster
	kind delete cluster --name $(KIND_CLUSTER) --kubeconfig $(KIND_KUBECONFIG)
