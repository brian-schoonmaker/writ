GOLANGCI_LINT_VERSION := v2.14.0
# MCP Inspector is optional and requires Node.js 22+.
INSPECTOR := npx -y @modelcontextprotocol/inspector@2.15.0

.PHONY: help build test lint fmt tidy fake fake-http probe inspect clean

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

fake: ## Run the fake upstream MCP server over stdio
	go run ./cmd/fakemcp

fake-http: ## Run the fake upstream MCP server at http://localhost:8090/mcp
	go run ./cmd/fakemcp -http :8090

probe: build ## List the fake upstream's tools with mcpprobe
	./bin/mcpprobe -cmd ./bin/fakemcp tools

inspect: build ## Open MCP Inspector's web UI against the fake upstream (Node 22+)
	$(INSPECTOR) ./bin/fakemcp

clean: ## Remove build output
	rm -rf bin
