GOLANGCI_LINT_VERSION := v2.14.0
# Build tools with the toolchain go.mod pins, not the tool's own minimum.
GO_TOOLCHAIN := $(shell sed -n 's/^toolchain //p' go.mod)
# MCP Inspector is optional and requires Node.js 22+.
INSPECTOR := npx -y @modelcontextprotocol/inspector@2.15.0
COMPOSE := docker compose
ADMIN ?= http://localhost:9791
# Render MCP server commit the tool catalog is generated from.
RENDER_MCP_COMMIT := eca26c531265
# Servers make start waits for. The gateway answers /healthz only once it has
# synced the upstream's tools.
READY_URLS := http://localhost:8181/status http://localhost:8090/mcp http://localhost:8790/healthz \
              http://localhost:8091/mcp http://localhost:8791/healthz \
              http://localhost:8793/healthz

.PHONY: help build test lint fmt tidy start stop restart reset-data audit status logs validate validate-all policy-test policy-build fake fake-http probe render-catalog render-real gateway inspect clean

help: ## Show available targets
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN{FS=":.*?## "}{printf "  %-12s %s\n", $$1, $$2}'

build: ## Build all binaries into ./bin
	go build -o bin/ ./cmd/...

test: ## Run tests with the race detector
	go test -race ./...

lint: ## Run golangci-lint (pinned version, no global install needed)
	GOTOOLCHAIN=$(GO_TOOLCHAIN) go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION) run

fmt: ## Format code
	gofmt -w .

tidy: ## Tidy go.mod/go.sum
	go mod tidy

start: ## Build and start the servers in Docker, then wait until they answer
	$(COMPOSE) up -d --build
	@# Progress dots only on a terminal; scripts and CI get one clean line per URL.
	@tty=0; if [ -t 1 ]; then tty=1; fi; \
	for url in $(READY_URLS); do \
		if [ $$tty = 1 ]; then printf 'waiting for %s ' $$url; fi; \
		for i in $$(seq 1 80); do \
			if curl -s -o /dev/null $$url; then \
				if [ $$tty = 1 ]; then printf '\rwaiting for %s ok\033[K\n' $$url; else echo "waiting for $$url ok"; fi; \
				continue 2; \
			fi; \
			if [ $$tty = 1 ]; then printf .; fi; \
			sleep 0.25; \
		done; \
		echo; echo "$$url did not become ready; see: make logs" >&2; exit 1; \
	done

stop: ## Stop and remove the Docker servers
	$(COMPOSE) down

restart: stop start ## Rebuild and restart the Docker servers

reset-data: ## Stop the servers and delete their persistent data (audit logs, signing keys, tokens, sandbox)
	$(COMPOSE) down --volumes

audit: build ## Follow the Render gateway's audit log (ADMIN=http://localhost:9790 for the generic one)
	./bin/writ audit tail -url $(ADMIN) -f

status: ## Show the Docker servers' state and ports
	$(COMPOSE) ps

logs: ## Follow the Docker servers' logs (Ctrl-C to exit)
	$(COMPOSE) logs -f

SLICE ?= 0
validate: ## Run one slice's validation script: make validate SLICE=0
	@bash scripts/validate/slice-$$(printf '%02d' $(SLICE)).sh

validate-all: ## Run every slice's validation script in order
	@set -e; for s in scripts/validate/slice-*.sh; do bash "$$s"; done

fake: ## Run the fake upstream locally over stdio (no Docker)
	go run ./cmd/fakemcp

fake-http: ## Run the fake upstream locally over HTTP on :8090 (no Docker)
	go run ./cmd/fakemcp -http :8090

probe: build ## List the fake upstream's tools with mcpprobe
	./bin/mcpprobe -cmd ./bin/fakemcp tools

policy-test: ## Run the Rego policy tests in policies/
	go run ./cmd/writ policy test

policy-build: ## Build policies/ into .writ/policy-bundle.tar.gz
	@mkdir -p .writ
	go run ./cmd/writ policy build -out .writ/policy-bundle.tar.gz

render-catalog: ## Regenerate internal/render/catalog.json (RENDER_MCP_COMMIT=main for latest)
	bash scripts/render-catalog.sh $(RENDER_MCP_COMMIT)

render-real: build policy-build ## Run the gateway on :8792 in front of the real Render MCP server (needs RENDER_API_KEY)
	@test -n "$$RENDER_API_KEY" || { echo 'RENDER_API_KEY is not set. Create a key at https://dashboard.render.com/settings#api-keys, then: export RENDER_API_KEY=rnd_...' >&2; exit 1; }
	@mkdir -p .writ
	WRIT_POLICY_BUNDLE=$(CURDIR)/.writ/policy-bundle.tar.gz ./bin/writ serve -upstream-preset render -listen :8792 \
		-audit-db .writ/render-real-audit.db -admin-listen 127.0.0.1:9792 -policy-config deploy/opa/local.yaml -identity-dir .writ -v

gateway: build policy-build ## Run the gateway locally on :8790 in front of a local fakemcp (no Docker)
	@mkdir -p .writ
	WRIT_POLICY_BUNDLE=$(CURDIR)/.writ/policy-bundle.tar.gz ./bin/writ serve -listen :8790 -upstream-name fake -upstream-cmd ./bin/fakemcp \
		-audit-db .writ/local-audit.db -admin-listen 127.0.0.1:9790 -policy-config deploy/opa/local.yaml -identity-dir .writ -v

inspect: build ## Open MCP Inspector's web UI against the fake upstream (Node 22+)
	$(INSPECTOR) ./bin/fakemcp

clean: ## Remove build output
	rm -rf bin
