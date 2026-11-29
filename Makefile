GOLANGCI_LINT_VERSION := v2.14.0
# MCP Inspector is optional and requires Node.js 22+.
INSPECTOR := npx -y @modelcontextprotocol/inspector@2.15.0
COMPOSE := docker compose
FAKEMCP_URL := http://localhost:8090/mcp

.PHONY: help build test lint fmt tidy start stop restart status logs validate validate-all fake fake-http probe inspect clean

help: ## Show available targets
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN{FS=":.*?## "}{printf "  %-12s %s\n", $$1, $$2}'

build: ## Build all binaries into ./bin
	go build -o bin/ ./cmd/...

test: ## Run tests with the race detector
	go test -race ./...

lint: ## Run golangci-lint (pinned version, no global install needed)
	go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION) run

fmt: ## Format code
	gofmt -w .

tidy: ## Tidy go.mod/go.sum
	go mod tidy

start: ## Build and start the servers in Docker, then wait until they answer
	$(COMPOSE) up -d --build
	@printf 'waiting for %s ' $(FAKEMCP_URL); \
	for i in $$(seq 1 40); do \
		if curl -s -o /dev/null $(FAKEMCP_URL); then echo ok; exit 0; fi; \
		printf .; sleep 0.25; \
	done; \
	echo; echo 'fakemcp did not become ready; see: make logs' >&2; exit 1

stop: ## Stop and remove the Docker servers
	$(COMPOSE) down

restart: stop start ## Rebuild and restart the Docker servers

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

inspect: build ## Open MCP Inspector's web UI against the fake upstream (Node 22+)
	$(INSPECTOR) ./bin/fakemcp

clean: ## Remove build output
	rm -rf bin
