GOLANGCI_LINT_VERSION := v2.14.0
GOVULNCHECK_VERSION := v1.11.0
ACTIONLINT_VERSION := v1.7.12
# Build tools with the toolchain go.mod pins, not the tool's own minimum.
GO_TOOLCHAIN := $(shell sed -n 's/^toolchain //p' go.mod)
COMPOSE := docker compose
ADMIN ?= http://localhost:9791
# Local Kubernetes (kind). The cluster gets its own kubeconfig so your
# ~/.kube/config and current context are never touched.
KIND_CLUSTER := writ
KUBECONFIG_WRIT := $(CURDIR)/.writ/kubeconfig
KUBECTL := kubectl --kubeconfig $(KUBECONFIG_WRIT)
# Render MCP server commit the tool catalog is generated from.
RENDER_MCP_COMMIT := 7466dedd7a9a
# Servers make start waits for. The gateway answers /healthz only once it has
# synced the upstream's tools.
READY_URLS := http://localhost:8181/status \
              http://localhost:8091/mcp http://localhost:8791/healthz \
              http://localhost:8793/healthz \
              http://localhost:8795/healthz http://localhost:8796/.well-known/openid-configuration \
              http://localhost:16686/ http://localhost:8804/api/v1/health \
              http://localhost:8797/messages

.PHONY: dist lab lab-ui lab-dev help build test test-web test-compose test-kind ci ci-off ci-on lint lint-go lint-web lint-actions vuln start stop reset-data audit status logs policy-build render-catalog render-real kind-up kind-down kind-forward clean

help: ## Show available targets
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN{FS=":.*?## "}{printf "  %-12s %s\n", $$1, $$2}'

build: ## Build all binaries into ./bin
	go build -o bin/ ./cmd/...

dist: lab-ui ## Build a release's downloads into dist/: make dist VERSION=0.1.0
	scripts/dist.sh $(VERSION)

test: ## Run the Go tests with the race detector: units, scenarios, and the writ program (no Docker)
	go test -race ./...

test-web: ## Type-check, test, and build the lab console, then drive it in a browser (Node 22)
	cd web/lab && npm run check:api && npm test && npm run build
	go build -o bin/ ./cmd/...
	cd web/lab && npm run e2e

test-compose: ## Test the Docker servers, in a Compose project of their own (stop yours first: same ports)
	go test -tags compose -count=1 -timeout 30m -v ./test/compose

test-kind: ## Test Writ on Kubernetes, on a kind cluster of its own
	go test -tags kind -count=1 -timeout 30m -v ./test/kind

# One after another: the Docker and Kubernetes suites share ports.
ci: lint vuln test test-web test-compose test-kind ## Run every check GitHub Actions runs, here (Docker, kind, Node 22)
	@echo "All checks passed."

ci-off: ## Stop GitHub Actions from running (then make ci is the only check)
	gh workflow disable checks.yml
	gh workflow disable vuln.yml

ci-on: ## Let GitHub Actions run again
	gh workflow enable checks.yml
	gh workflow enable vuln.yml

lint: lint-go lint-web lint-actions ## Lint the Go code, the lab console (Node 22), and the CI workflow

lint-go: ## Run golangci-lint (pinned version, no global install needed)
	GOTOOLCHAIN=$(GO_TOOLCHAIN) go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION) run

lint-web: ## Run oxlint on the lab console (after npm ci in web/lab)
	cd web/lab && npm run lint

lint-actions: ## Run actionlint on .github/workflows, and check that actions are pinned to a commit
	@! grep -rnE '^[ -]*uses:' .github | grep -vE 'uses: (\./|[^@]+@[0-9a-f]{40} # v)'
	GOTOOLCHAIN=$(GO_TOOLCHAIN) go run github.com/rhysd/actionlint/cmd/actionlint@$(ACTIONLINT_VERSION)

vuln: ## Check for known vulnerabilities in the Go code and the npm dependencies
	GOTOOLCHAIN=$(GO_TOOLCHAIN) go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...
	cd web/lab && npm audit
	cd deploy/fs-gateway && npm audit

# The admin token of the Docker gateways; the writ CLI reads it from here.
.writ/admin-token:
	@mkdir -p .writ
	@umask 077 && openssl rand -hex 32 > $@

start: .writ/admin-token ## Build and start the servers in Docker, then wait until they answer
	@WRIT_ADMIN_TOKEN="$$(cat .writ/admin-token)" $(COMPOSE) up -d --build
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

reset-data: ## Stop the servers and delete their persistent data (audit logs, signing keys, tokens, sandbox)
	$(COMPOSE) down --volumes

# The oldest Node the console's dependencies work with, from its package.json.
NODE_MIN := $(shell sed -n 's/.*"node": ">=\(.*\)".*/\1/p' web/lab/package.json)
NODE_OK := node -e 'const [a,b]=[process.versions.node,"$(NODE_MIN)"].map(v=>v.split(".").map(Number)); const i=a.findIndex((n,i)=>n!==b[i]); process.exit(i<0||a[i]>b[i]?0:1)'

lab: lab-ui build ## Build the console and serve the scenario lab at http://localhost:8799 on ./scenarios
	./bin/writ lab -servers scenarios/servers.yaml

lab-ui: ## Build the lab's web console into internal/labui/dist (needs Node 22; with nvm: nvm install)
	@$(NODE_OK) 2>/dev/null || { echo "The lab console needs Node $(NODE_MIN) or newer (found: $$(node --version 2>/dev/null || echo none)). With nvm: nvm install"; exit 1; }
	cd web/lab && npm ci --no-audit --no-fund && npm run build

lab-dev: ## Run the console with hot reload on http://localhost:5173 (start make lab in another terminal)
	cd web/lab && npm run dev

audit: build ## Follow the Render gateway's audit log (ADMIN=http://localhost:9793 for the files one)
	./bin/writ audit tail -url $(ADMIN) -f

status: ## Show the Docker servers' state and ports
	$(COMPOSE) ps

logs: ## Follow the Docker servers' logs (Ctrl-C to exit)
	$(COMPOSE) logs -f

policy-build: ## Build policies/ into .writ/policy-bundle.tar.gz
	@mkdir -p .writ
	go run ./cmd/writ policy build -out .writ/policy-bundle.tar.gz

kind-up: ## Create the "writ" kind cluster, load the images, deploy the controller and the demo
	@mkdir -p .writ
	@kind get clusters 2>/dev/null | grep -qx $(KIND_CLUSTER) || kind create cluster --name $(KIND_CLUSTER) --kubeconfig $(KUBECONFIG_WRIT) --wait 120s
	@kind export kubeconfig --name $(KIND_CLUSTER) --kubeconfig $(KUBECONFIG_WRIT) >/dev/null
	docker build -q -t writ:dev . >/dev/null
	docker build -q -t writ-devtools:dev --target devtools . >/dev/null
	kind load docker-image writ:dev writ-devtools:dev --name $(KIND_CLUSTER)
	$(KUBECTL) apply -k deploy/k8s
	@# Same tag, new image: restart so pods pick it up.
	$(KUBECTL) -n writ-system rollout restart deploy/writ-controller >/dev/null
	$(KUBECTL) -n writ-system rollout status deploy/writ-controller --timeout=120s
	$(KUBECTL) apply -k deploy/k8s/demo
	$(KUBECTL) -n writ-demo rollout restart deploy/rendersim >/dev/null
	$(KUBECTL) -n writ-demo rollout status deploy/rendersim --timeout=120s
	@for i in $$(seq 1 60); do $(KUBECTL) -n writ-demo get deploy/writ-gw-render >/dev/null 2>&1 && break; sleep 1; done
	$(KUBECTL) -n writ-demo rollout restart deploy/writ-gw-render >/dev/null
	$(KUBECTL) -n writ-demo rollout status deploy/writ-gw-render --timeout=120s
	$(KUBECTL) apply -k deploy/k8s/approvals
	$(KUBECTL) -n writ-system rollout restart deploy/writ-approvals >/dev/null
	$(KUBECTL) -n writ-system rollout status deploy/writ-approvals --timeout=120s
	@echo; echo "Ready. Use: kubectl --kubeconfig .writ/kubeconfig get mcpupstreams,writpolicies -A"

kind-down: ## Delete the "writ" kind cluster
	kind delete cluster --name $(KIND_CLUSTER) --kubeconfig $(KUBECONFIG_WRIT)

kind-forward: ## Port-forward the demo: gateway :8794 (admin :9794), approvals site :8795, dev IdP :8796, inbox :8797 (Ctrl-C to stop)
	@trap 'kill 0' INT TERM EXIT; \
	$(KUBECTL) -n writ-demo port-forward deploy/writ-gw-render 8794:8080 9794:9090 & \
	$(KUBECTL) -n writ-system port-forward svc/writ-approvals 8795:8795 & \
	$(KUBECTL) -n writ-demo port-forward svc/writ-idp 8796:8796 & \
	$(KUBECTL) -n writ-demo port-forward svc/writ-inbox 8797:8797 & \
	wait

render-catalog: ## Regenerate internal/render/catalog.json (RENDER_MCP_COMMIT=main for latest)
	bash scripts/render-catalog.sh $(RENDER_MCP_COMMIT)

render-real: build policy-build ## Run the gateway on :8792 in front of the real Render MCP server (needs RENDER_API_KEY)
	@test -n "$$RENDER_API_KEY" || { echo 'RENDER_API_KEY is not set. Create a key with only the permissions your agents need at https://dashboard.render.com/settings#api-keys, then: export RENDER_API_KEY=rnd_...' >&2; exit 1; }
	@mkdir -p .writ
	WRIT_POLICY_BUNDLE=$(CURDIR)/.writ/policy-bundle.tar.gz ./bin/writ serve -upstream-preset render -listen 127.0.0.1:8792 \
		-audit-db .writ/render-real-audit.db -admin-listen 127.0.0.1:9792 -policy-config deploy/opa/local.yaml -identity-dir .writ -v

clean: ## Remove build output
	rm -rf bin
