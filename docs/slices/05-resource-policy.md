# Slice 5: Resource-aware policy (protected environments)

**Status:** done · **Cost:** offline · **Script:** [`scripts/validate/slice-05.sh`](../../scripts/validate/slice-05.sh)

## Goal

Let policy depend on *what* a call targets, not just which tool it is: an
agent may deploy to staging but not to production. The gateway looks up the
facts (a service's environment); policy decides what they mean.

## What shipped

| Piece | Where | Why it matters |
|---|---|---|
| Resources in policy input | `internal/policy/resource.go` | `input.resources`: `{type, id, name, environmentId, resolved, error}`. |
| Render resolver | `internal/render/resolver.go` | Resolves `serviceId` via Render's read-only `get_service` (gateway credentials), cached 30s; failures are unresolved, never cached. |
| Protected environments | `policies/writ/authz.rego`, `data.json` | Destructive tools on a service in a protected environment are denied; writes or destructive calls on an unresolvable target are denied. 9 new Rego tests (19 total). |
| Policy data | `policies/writ/data.json` | Maps `evm-sim-staging` → `staging`, `evm-sim-production` → `production`; protects `production`. |
| Audit | `internal/audit` | Each event records the resources its decision considered (new `resources` column, migrated in place). |
| CLI | `writ policy eval -resources '[…]'` | What-if questions with targets. |
| Decision record | [ADR 0008](../adr/0008-resource-resolution.md) | Why the gateway resolves facts and policy interprets them. |

The rule mirrors Render's own protected environments, which block destructive
changes by the Developer role, and applies it to agents:

| Call | Target | Decision |
|---|---|---|
| `trigger_deploy` | `srv-sim-staging-api` (staging) | allowed |
| `trigger_deploy` | `srv-sim-prod-api` (production) | **denied** |
| `update_environment_variables` | `srv-sim-prod-worker` (production) | **denied** |
| `list_deploys`, `get_service` | production services | allowed (reads) |
| `trigger_deploy` | `srv-does-not-exist` | **denied** (environment unknown) |

To use this with real Render, run `list_services` through the gateway, note
each service's `environmentId`, and add those IDs to
`upstreams.render.environments` in `policies/writ/data.json`.

## Validate automatically

```sh
cd ~/repos/writ
make validate SLICE=5
```

Expected: `All 22 checks passed.` The script briefly unprotects production
in `policies/writ/data.json` and restores it; it refuses to run if
`policies/` has uncommitted changes.

## Validate by hand

Run these from `~/repos/writ`. Each block is safe to paste as-is.

### 1. Policy tests pass

```sh
make build && ./bin/writ policy test | tail -n 3
```

Expected: `19/19 policy tests passed`.

### 2. What-if: the same deploy in two environments

```sh
./bin/writ policy eval -tool trigger_deploy -class destructive -resources '[{"type":"service","id":"srv-1","name":"api","environmentId":"evm-sim-production","resolved":true}]' | jq -c .
./bin/writ policy eval -tool trigger_deploy -class destructive -resources '[{"type":"service","id":"srv-2","name":"api","environmentId":"evm-sim-staging","resolved":true}]' | jq -c .
```

Expected: `"allow":false` with `... is in protected environment "production"; trigger_deploy is destructive`,
then `"allow":true`.

### 3. Start the servers and open a session

```sh
make start
RG=http://localhost:8791/mcp
H=(-H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream')
SID=$(curl -s -D - -o /dev/null "$RG" "${H[@]}" -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"curl","version":"0"}}}' | awk 'tolower($1)=="mcp-session-id:" {print $2}' | tr -d '\r'); echo "SID=$SID"
```

Expected: `SID=<random id>`.

### 4. Deploy to staging: allowed

```sh
curl -s "$RG" "${H[@]}" -H "Mcp-Session-Id: $SID" -d '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"trigger_deploy","arguments":{"serviceId":"srv-sim-staging-api"}}}' | jq -c '.result.content[0].text | fromjson | {id, status}'
```

Expected: `{"id":"dep-sim-staging-api-2","status":"created"}`.

### 5. Deploy to production: denied (negative case)

```sh
curl -s "$RG" "${H[@]}" -H "Mcp-Session-Id: $SID" -d '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"trigger_deploy","arguments":{"serviceId":"srv-sim-prod-api"}}}' | jq -r '.result.content[0].text'
```

Expected: `writ: denied by policy: service srv-sim-prod-api (api-production) is in protected environment "production"; trigger_deploy is destructive`.

### 6. Reading production still works

```sh
curl -s "$RG" "${H[@]}" -H "Mcp-Session-Id: $SID" -d '{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"list_deploys","arguments":{"serviceId":"srv-sim-prod-api"}}}' | jq -c '[.result.content[0].text | fromjson | .[] | {id, status}]'
```

Expected: one deploy, `dep-sim-prod-api-1` `live`. The denied deploy in
step 5 never reached Render.

### 7. An unknown service is denied (fail closed)

```sh
curl -s "$RG" "${H[@]}" -H "Mcp-Session-Id: $SID" -d '{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"trigger_deploy","arguments":{"serviceId":"srv-does-not-exist"}}}' | jq -r '.result.content[0].text'
```

Expected: `writ: denied by policy: could not determine the environment of service srv-does-not-exist (...); trigger_deploy is not allowed on an unknown target`.

### 8. The audit log shows what each decision looked at

```sh
curl -s 'http://localhost:9791/audit/events?tool=trigger_deploy&limit=3' | jq -c '.events[] | {outcome, resources: [.resources[]? | {id, environmentId}]}'
```

Expected: staging `ok`, production `denied`, and the unknown service `denied`
with no `environmentId`.

### 9. Unprotect production, then protect it again (no restart)

```sh
jq '.upstreams.render.protected_environments = []' policies/writ/data.json > /tmp/writ-data.json && mv /tmp/writ-data.json policies/writ/data.json
sleep 3
curl -s "$RG" "${H[@]}" -H "Mcp-Session-Id: $SID" -d '{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"trigger_deploy","arguments":{"serviceId":"srv-sim-prod-api"}}}' | jq -r '.result.isError // "ok"'
git checkout policies/writ/data.json
sleep 3
curl -s "$RG" "${H[@]}" -H "Mcp-Session-Id: $SID" -d '{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"trigger_deploy","arguments":{"serviceId":"srv-sim-prod-api"}}}' | jq -r '.result.content[0].text' | cut -c1-60
```

Expected: `ok`, then `writ: denied by policy: service srv-sim-prod-api (api-produc`
(the first 60 characters of the denial).

### 10. Stop the servers

```sh
make stop
git status --short policies/
```

Expected: no changes under `policies/`.

## Troubleshooting

- **Production deploy allowed in step 5:** check
  `jq .upstreams.render policies/writ/data.json` and
  `curl -s http://localhost:8181/status`.
- **Everything targeting services is denied:** the gateway can't reach the
  simulator to look services up; see `make logs`.
