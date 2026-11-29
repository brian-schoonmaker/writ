# Slice 4: Tool classes and policy (OPA)

**Status:** done · **Cost:** offline · **Script:** [`scripts/validate/slice-04.sh`](../../scripts/validate/slice-04.sh)

## Goal

Decide every tool call before it is forwarded, with policy that behaves the
same on a laptop, in CI, and in production. Classify each upstream's tools
(read / write / destructive / unknown), deny what can't be classified, and
let operators put an upstream in read-only mode without restarting anything.

## What shipped

| Piece | Where | Why it matters |
|---|---|---|
| Tool classes and profiles | `internal/policy/class.go`, `render.Profile()` | Generic profile reads MCP annotations (no annotations → unknown). The Render profile corrects `list_workspaces` and `select_workspace` to read. All 53 Render tools classify: 36 read, 9 write, 8 destructive. |
| Embedded OPA engine | `internal/policy/engine.go` | OPA Go SDK with standard OPA config. Waits for a bundle before serving; errors deny. |
| Default policy | `policies/writ/authz.rego`, `policies/writ/data.json` | Denies unknown classes; per-upstream `readwrite` / `readonly` modes. 10 Rego tests. |
| Bundles | `internal/policy/bundle.go` | Compiles before packaging; content-hash revisions; dev bundle server with ETags and last-good fallback. |
| CLI | `writ policy test / build / serve / eval` | No OPA CLI needed. |
| Gateway enforcement | `internal/gateway` | Classify → decide → forward or deny. Denials never reach the upstream. |
| Audit | `internal/audit` | New `denied` outcome; `class`, `decisionId`, `policyRevision` columns. Slice 3 audit files migrate in place. |
| OPA configs | `deploy/opa/` | `docker.yaml` (bundle server), `local.yaml` (file), `production.example.yaml` (HTTPS + credentials + decision logs). |
| Docker | `docker-compose.yml` | New `policy` service on `127.0.0.1:8181` serving `./policies`. |
| Decision record | [ADR 0007](../adr/0007-opa-policy.md) | Why OPA, why embedded, why bundles everywhere. |

How a call flows now:

```
agent → gateway
          audit: record call (fail closed)
          classify tool (profile)          → read | write | destructive | unknown
          OPA: data.writ.authz.decision    → {allow, reasons}
            deny  → "writ: denied by policy: <reasons>"   (audit: denied)
            allow → forward to upstream                   (audit: ok / tool_error / …)
```

## Validate automatically

```sh
cd ~/repos/writ
make validate SLICE=4
```

Expected: `All 32 checks passed.` The script switches Render to read-only by
editing `policies/writ/data.json` and restores it on exit. It refuses to run if
`policies/` has uncommitted changes.

## Validate by hand

Run these from `~/repos/writ`. Each block is safe to paste as-is.

### 1. Policy tests pass

```sh
make build && ./bin/writ policy test
```

Expected: every line `PASS` and `N/N policy tests passed` (10 tests as of slice 4;
later slices add more).

### 2. Ask the policy a what-if question

```sh
./bin/writ policy eval -upstream render -tool trigger_deploy -class destructive
./bin/writ policy eval -upstream fake -tool reset_store -class unknown
```

Expected: `"allow": true`, then `"allow": false` with the reason
`reset_store is unclassified; Writ denies tools it can't classify`.

### 3. Start everything

```sh
make start
curl -s http://localhost:8181/status
```

Expected: five `waiting for ... ok` lines (the bundle server first), then
`ok` and `revision: <12 hex chars>`.

### 4. Set up shell variables and sessions

```sh
GW=http://localhost:8790/mcp
RG=http://localhost:8791/mcp
H=(-H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream')
INIT='{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"curl","version":"0"}}}'
GSID=$(curl -s -D - -o /dev/null "$GW" "${H[@]}" -d "$INIT" | awk 'tolower($1)=="mcp-session-id:" {print $2}' | tr -d '\r'); echo "GSID=$GSID"
RSID=$(curl -s -D - -o /dev/null "$RG" "${H[@]}" -d "$INIT" | awk 'tolower($1)=="mcp-session-id:" {print $2}' | tr -d '\r'); echo "RSID=$RSID"
```

Expected: two session IDs.

### 5. Unclassified tools are denied (negative case)

```sh
curl -s "$GW" "${H[@]}" -H "Mcp-Session-Id: $GSID" -d '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"reset_store","arguments":{}}}' | jq -r '.result.content[0].text'
```

Expected: `writ: denied by policy: reset_store is unclassified; Writ denies tools it can't classify`.
The fake upstream's `reset_store` has no annotations, so Writ won't guess.

### 6. In readwrite mode, a Render deploy is allowed

```sh
curl -s "$RG" "${H[@]}" -H "Mcp-Session-Id: $RSID" -d '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"trigger_deploy","arguments":{"serviceId":"srv-sim-staging-api"}}}' | jq -c '.result.content[0].text | fromjson | {id, status}'
```

Expected: `{"id":"dep-sim-staging-api-2","status":"created"}`.

### 7. Switch Render to read-only by editing the policy data

```sh
jq '.upstreams.render.mode = "readonly"' policies/writ/data.json > /tmp/writ-data.json && mv /tmp/writ-data.json policies/writ/data.json
git diff policies/writ/data.json
```

Expected: a one-line diff changing `render` to `"readonly"`. No restart.

### 8. Within a couple of seconds, deploys are denied but reads work

```sh
sleep 3
curl -s "$RG" "${H[@]}" -H "Mcp-Session-Id: $RSID" -d '{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"trigger_deploy","arguments":{"serviceId":"srv-sim-staging-api"}}}' | jq -r '.result.content[0].text'
curl -s "$RG" "${H[@]}" -H "Mcp-Session-Id: $RSID" -d '{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"list_workspaces","arguments":{}}}' | jq -r '.result.isError // "ok"'
```

Expected: `writ: denied by policy: upstream "render" is read-only; trigger_deploy is a destructive tool`,
then `ok`. Render marks `list_workspaces` as not read-only; Writ's Render
profile corrects that, so read-only agents can still find their workspace.

### 9. The audit log shows the denial and which policy made it

```sh
./bin/writ audit tail -url http://localhost:9791 -n 4
curl -s 'http://localhost:9791/audit/events?outcome=denied&limit=1' | jq -c '.events[0] | {tool, class, outcome, decisionId, policyRevision}'
```

Expected: a table with `OUTCOME` `denied`, `CLASS` `destructive`, and the
reason in `DETAIL`; then the same event with a decision ID and a policy
revision different from the one in step 3.

### 10. A broken policy edit doesn't take enforcement down (negative case)

```sh
printf 'package writ.authz\n\noops := \n' > policies/writ/broken.rego
sleep 3
curl -s -w '[%{http_code}]\n' http://localhost:8181/status
curl -s "$RG" "${H[@]}" -H "Mcp-Session-Id: $RSID" -d '{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"trigger_deploy","arguments":{"serviceId":"srv-sim-staging-api"}}}' | jq -r '.result.content[0].text'
```

Expected: `error: read policies ...: rego_parse_error ...` and `[422]` from
the bundle server, and the deploy is still denied by the last good (read-only)
policy.

### 11. Restore the policy

```sh
rm policies/writ/broken.rego
git checkout policies/writ/data.json
sleep 3
curl -s "$RG" "${H[@]}" -H "Mcp-Session-Id: $RSID" -d '{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"trigger_deploy","arguments":{"serviceId":"srv-sim-staging-api"}}}' | jq -r '.result.isError // "ok"'
git status --short policies/
```

Expected: `ok` and no changes under `policies/`.

### 12. Production config: same format, credentials from the environment

```sh
./bin/writ serve -upstream-cmd ./bin/fakemcp -policy-config deploy/opa/production.example.yaml 2>&1 | tail -n 1
```

Expected: `... environment variables not set: WRIT_BUNDLE_TOKEN, WRIT_DECISION_LOG_TOKEN`.
Compare `deploy/opa/docker.yaml` and `deploy/opa/production.example.yaml`:
only the bundle source, credentials, and reporting differ.

### 13. Stop the servers

```sh
make stop
```

## Troubleshooting

- **Port 8181 busy:** `lsof -nP -iTCP:8181 -sTCP:LISTEN`.
- **Step 8 still allows the deploy:** wait another second or two; gateways
  poll every 1–2 seconds. Check `curl -s http://localhost:8181/status`.
- **Gateways don't start:** `make logs`; a gateway waits for a policy bundle
  and gives up after 60 seconds if the bundle server isn't serving one.
