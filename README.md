# Writ

**Scoped, short-lived, auditable access for AI agents.**

Writ is a gateway that sits between AI agents and the MCP servers and APIs they
operate. Agents get short-lived credentials that say what they may do, for
whom, and until when. Every tool call is checked against policy, risky calls
can require human approval, and everything is audited. Upstream secrets stay
in the gateway and never reach the agent.

Writ ships with a first-class adapter for the
[Render MCP server](https://render.com/docs/mcp-server), and works in front of
any MCP server through a generic adapter.

> Status: early development. See the [roadmap](docs/ROADMAP.md) for the
> slice-by-slice plan and what each slice lets you verify.

## See it in two minutes

With Docker (Compose v2), curl, and Go 1.21+ (`go` downloads the pinned
toolchain by itself):

```sh
make start    # offline servers: nothing to sign up for or pay for
```

Open the lab at http://localhost:8804, sign in as bob@example.com, and take
the **Tour**. It shows what Writ does with each kind of call: scoped agent
tokens, policy decisions, human approval, and the audit log. Then run any
scenario, or build your own.

To see an agent's call wait for you, ask for a production deploy through the
Docker gateway:

```sh
make build
TOKEN=$(./bin/writ token issue -agent deploy-bot -for alice -scope render:destructive -q)
./bin/mcpprobe -timeout 5m -url http://localhost:8791/mcp -token "$TOKEN" \
  call trigger_deploy '{"serviceId":"srv-sim-prod-api"}'
```

It waits. Open the inbox (http://localhost:8797, where Slack would be), follow
the link, sign in as bob@example.com, and approve: the deploy goes through.
The dashboard (http://localhost:8795/dashboard) shows the call.

## Running the servers (Docker)

```sh
make start    # build the image, start servers, wait until they answer
make status   # what's running, on which ports
make logs     # follow logs (Ctrl-C to exit)
make stop     # stop and remove the containers
```

| Server | URL | Admin API (localhost only) | What it is |
|---|---|---|---|
| policy | http://localhost:8181/status | | OPA bundle service for `policies/` (development) |
| gateway-render | http://localhost:8791/mcp | http://localhost:9791 | Writ in front of Render (simulated); agents need no key |
| rendersim | http://localhost:8091/mcp | | Offline Render MCP simulator; requires the API key |
| gateway-files | http://localhost:8793/mcp | http://localhost:9793 | Writ in front of the official filesystem MCP server (stdio), config only |
| lab | http://localhost:8804 | | The scenario lab, behind sign-in |
| approvals site | http://localhost:8795 | | Requests to approve, and the dashboard (served by gateway-render) |
| inbox | http://localhost:8797 | | Shows the messages Slack would get (development) |
| dev IdP | http://localhost:8796 | | Sign in by picking a user (development) |
| Jaeger | http://localhost:16686 | | Traces of every call |

Every tool call is decided by policy (OPA, loaded as a bundle from the
`policy` service) before it is forwarded. Edit `policies/writ/data.json` to put
an upstream in read-only mode or change which environments are protected
(production is, by default: agents can deploy to staging but not
production; the Docker servers ask a person instead); gateways pick it up
within seconds. Test and
inspect policy with `writ policy test` and `writ policy eval`.

Agents identify themselves with short-lived tokens issued by the gateway:
`writ token issue -agent deploy-bot -for alice -scope render:read` (then
`Authorization: Bearer <token>`). Policy enforces the token's scopes; the
audit log records `deploy-bot for alice`. The policy
requires a token; only the Docker servers, which hold simulated data, also
take calls without one (`deploy/opa/simulators.json`).

Policy can also require a human: set `protected_action` to `"approve"` and
production deploys wait for an approver, as they do on the Docker servers.
Approvers get a link (in Slack, or
the dev inbox at http://localhost:8797), sign in with SSO on the approvals
site (http://localhost:8795; the dev IdP lets you pick alice, bob, or
mallory), and approve or deny. Policy decides who may approve, and nobody
approves calls made on their own behalf. See
[slice 11](docs/slices/11-approver-experience.md). `writ approvals`
lists what is waiting; on a gateway without an approvals site,
`writ approve <id> -as EMAIL` decides. Unanswered requests time out as
denials.

The gateway's own upstream credential can rotate too: short-lived
credentials from a token service (`-upstream-oauth-token-url`) or a file
that something else rotates (`-upstream-token-file`), with no restart and no
agent impact ([slice 13](docs/slices/13-short-lived-credentials.md)).

`writ report` compares what each agent may do with what it actually did and
suggests the narrowest scopes and policy, with the commands to apply them
([slice 12](docs/slices/12-least-privilege-report.md)).

Every tool call through a gateway is recorded. Follow it with `make audit`, or
`writ audit tail -url http://localhost:9791`. The admin APIs need a token,
which `make start` keeps in `.writ/admin-token` for the `writ` CLI ([with
curl](docs/curl.md#the-admin-api)). Audit logs persist across
`make stop`; `make reset-data` deletes them. The log is tamper-evident: each
finished call is hash-chained to the one before and signed, and
`writ audit verify` names any event that was changed or removed. Every call
is also an OpenTelemetry trace (policy, approval, upstream), viewable in
Jaeger at http://localhost:16686 and linked to its audit event
([slice 15](docs/slices/15-hardening.md)). What Writ defends against, and
what it doesn't: [docs/threat-model.md](docs/threat-model.md).

Try your own setups and scenarios without Docker: each scenario in
[`scenarios/`](scenarios/README.md) declares a gateway (upstream, policy
settings, agents) and steps with expected results, and
`./bin/writ scenario run scenarios/` runs each one in its own sandboxed
gateway ([slice 16](docs/slices/16-scenario-engine.md)). `make lab` serves
the same files over an HTTP API at http://localhost:8799 (OpenAPI at
`/api/v1/openapi.yaml`): create, validate, and run scenarios, follow runs
live, and see each call's trace ([slice 17](docs/slices/17-lab-api.md)),
with a web console at the same address: build scenarios in the browser and
watch each call's path through Writ (identity, target, policy, approval,
upstream, audit) as it runs ([slice 18](docs/slices/18-lab-console.md);
the console needs Node 22.12+ to build: `nvm use`). Pause a run and approve
or deny a waiting call yourself, compare one scenario across setups, and
see every policy setting next to its default
([slice 19](docs/slices/19-lab-compare-approvals.md)). New to Writ? Open
**Tour** in the lab. Running it for a team, behind sign-in: see
[docs/lab.md](docs/lab.md).

![The lab's guided tour](docs/images/lab-tour.png)

For the real Render MCP server: `export RENDER_API_KEY=rnd_...` then
`make render-real` (gateway on http://localhost:8792/mcp).

```sh
./bin/mcpprobe -url http://localhost:8791/mcp call list_services   # through Writ
```

Point an MCP client at the gateway, e.g. Claude Code:
`claude mcp add --transport http writ-local http://localhost:8791/mcp`.

With curl, see [docs/curl.md](docs/curl.md). MCP over HTTP needs an
`initialize` POST and a session header, so a bare `curl` GET is rejected.

## Layout

```
cmd/writ              the gateway (writ serve)
internal/gateway      mirrors upstream tools and forwards calls
internal/upstream     generic adapters (HTTP, stdio) and credential injection
api/v1alpha1          Kubernetes API: WritPolicy, MCPUpstream
internal/controller   controller: policy bundle service, gateway Deployments
deploy/k8s/           CRDs, controller manifests, demo
internal/policy       tool classes, embedded OPA engine, bundles
policies/             Rego policies, their tests, and settings (data.json)
deploy/opa/           OPA configs: docker, local file, production example
internal/identity     agent tokens: issue, verify, revoke, JWKS
internal/exchange     RFC 8693 token exchange for Kubernetes workloads
internal/k8sauth      ServiceAccount token verification (OIDC discovery + JWKS)
internal/adminapi     admin API: tokens, approvals, audit log, behind the admin token
internal/stack        assembles a gateway: policy, identity, audit, approvals
internal/websession   browser sign-in shared by the approvals site and the lab
internal/approval     approval requests, approver policy, notifications
internal/approvalweb  approvals site: SSO sign-in, shareable request links
internal/oidc         OpenID Connect sign-in (PKCE) and ID token checks
internal/notify       Slack-compatible webhook notifications
internal/k8sapprove   approval requests as Kubernetes AccessRequests
internal/privilege    least-privilege report: granted vs. used, suggestions
internal/audit        audit log: middleware, redaction, SQLite, hash chain, verify
internal/telemetry    OpenTelemetry tracing of tool calls (OTLP/HTTP)
internal/lab          scenario engine: setup/scenario files, sandboxed gateways, runs
internal/labapi       lab HTTP API (/api/v1, openapi.yaml): files, runs (SSE), traces
internal/labui        serves the embedded lab console (built from web/lab)
web/lab/              lab console: React + TypeScript (make lab-ui, make lab-dev)
scenarios/            setups and scenarios (writ scenario run scenarios/)
internal/render       Render adapter and Render's tool catalog (generated)
internal/rendersim    offline Render MCP simulator (cmd/rendersim)
tools/rendercatalog   generates the catalog from Render's source (make render-catalog)
Dockerfile            one image with every binary
docker-compose.yml    the servers `make start` runs
deploy/fs-gateway/    the pinned third-party filesystem MCP server for the fs-gateway image
cmd/fakemcp           fake upstream MCP server (stdio or HTTP)
cmd/mcpprobe          minimal MCP client for manual verification
cmd/writ-dev          offline dev IdP and webhook inbox (not for production)
internal/fakeupstream fake server's tools: read, write, destructive, unannotated
docs/ROADMAP.md       the slice plan
docs/slices/          one doc per slice, with steps to try it by hand
test/compose          tests of the Docker servers (make test-compose)
test/kind             tests on a kind cluster (make test-kind)
internal/e2e          what the end-to-end tests share: MCP client, browser sign-in
docs/adr/             architecture decision records
docs/threat-model.md  assets, attackers, mitigations per component, residual risks
docs/lab.md           the scenario lab: what it is, running it for a team
```

`make help` lists all targets.

## Kubernetes

```sh
make kind-up       # local kind cluster with the controller and a demo gateway
make kind-forward  # gateway MCP on :8794, admin on :9794
make kind-down
```

`kubectl apply` a `WritPolicy` (cluster policy, served to every gateway as an
OPA bundle) or an `MCPUpstream` (the controller runs a gateway for it). Agents
in the cluster need no secrets: they exchange their projected ServiceAccount
token for a Writ token at the gateway's `/token` endpoint (RFC 8693). Calls
that need approval become `AccessRequest` objects, decided on one approvals
site for the whole cluster; the API server lets nothing else approve them.
See slices [9](docs/slices/09-kubernetes-controller.md),
[10](docs/slices/10-workload-identity.md), and
[11b](docs/slices/11b-kubernetes-approvals.md), and `deploy/k8s/`.

## Security

To report a vulnerability, follow [SECURITY.md](SECURITY.md); please don't open
a public issue. What Writ defends against, and what it doesn't:
[docs/threat-model.md](docs/threat-model.md).

## License

Writ is open core. This repository is licensed under [Apache-2.0](LICENSE);
commercial features are licensed separately. See
[ADR 0004](docs/adr/0004-open-core-licensing.md) and
[CONTRIBUTING.md](CONTRIBUTING.md).
