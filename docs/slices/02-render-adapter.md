# Slice 2: Render adapter and simulator

**Status:** done · **Cost:** offline (real Render: free account, optional) · **Script:** [`scripts/validate/slice-02.sh`](../../scripts/validate/slice-02.sh)

## Goal

Put Writ in front of the [Render MCP server](https://render.com/docs/mcp-server)
so agents use Render's tools without ever holding a Render API key. Make the
whole thing demonstrable offline with a simulator that serves Render's real
tool catalog, so the policies written in later slices apply unchanged to
`mcp.render.com`.

## What shipped

| Piece | Where | Why it matters |
|---|---|---|
| `CredentialSource` + bearer injection | `internal/upstream` | The gateway adds `Authorization: Bearer <key>` to every upstream request. Agents never see the key. A 401/403 is a typed `ErrUnauthorized`, so the gateway fails fast instead of retrying. |
| Render adapter | `internal/render` | Generic HTTP upstream + Render endpoint + `RENDER_API_KEY`. `writ serve -upstream-preset render`. |
| Render tool catalog | `internal/render/catalog.json` | All 53 Render tools (names, descriptions, schemas, annotations), extracted from Render's source at a pinned commit. |
| Catalog generator | `tools/rendercatalog`, `make render-catalog` | Parses Render's Go source with `go/ast`. Never builds or runs it. See [ADR 0005](../adr/0005-render-catalog-from-source.md). |
| Render simulator | `internal/rendersim`, `cmd/rendersim` | Serves the full catalog, simulates core tools over seeded data, requires an API key like Render. |
| Docker | `docker-compose.yml` | Adds `rendersim` (8091) and `gateway-render` (8791). |

Simulated tools: `list_workspaces`, `get_selected_workspace`,
`select_workspace`, `list_services`, `get_service`, `list_deploys`,
`get_deploy`, `trigger_deploy`, `update_environment_variables`, `list_logs`,
`approve_blueprint`. Every other tool is listed with its real schema and
returns `rendersim: <tool> is not simulated`.

Seeded services:

| Service | Environment |
|---|---|
| `srv-sim-staging-api` | `evm-sim-staging` |
| `srv-sim-prod-api` | `evm-sim-production` |
| `srv-sim-prod-worker` | `evm-sim-production` |

What the catalog already tells us for later slices: Render marks
`trigger_deploy`, `update_environment_variables`, and `approve_blueprint` as
destructive, `list_workspaces` as *not* read-only, and `update_web_service` as
read-only (it only returns a dashboard link). Writ's Render profile (slice 4)
will be able to override hints like these.

Right now any agent connected to the gateway can deploy to production. Slices
4–6 add policy and approval at exactly this point.

## Validate automatically

```sh
cd ~/repos/writ
make validate SLICE=2
```

Expected: `All 36 checks passed.` and one `NOTE` saying the real-Render step
was skipped. Extra, opt-in checks:

```sh
CHECK_CATALOG=1 make validate SLICE=2
```

Regenerates the catalog from GitHub and confirms it is byte-identical.

```sh
RENDER_API_KEY=rnd_your_real_key make validate SLICE=2
```

Also runs read-only checks against the real `mcp.render.com` through Writ and
reports any drift between Render's live tool list and the catalog.

## Validate by hand

Run these from `~/repos/writ`. Each block is safe to paste as-is.

### 1. Tests pass

```sh
make test
```

Expected: `ok` for `internal/render`, `internal/rendersim`, `internal/upstream`,
and the earlier packages.

### 2. Inspect the catalog

```sh
jq -r '"\(.source)@\(.commit): \(.tools | length) tools"' internal/render/catalog.json
jq -c '.tools[] | select(.name=="trigger_deploy") | {name, annotations, required: .inputSchema.required}' internal/render/catalog.json
```

Expected: `github.com/render-oss/render-mcp-server@eca26c531265: 53 tools`,
then `trigger_deploy` with `"destructiveHint":true` and `"required":["serviceId"]`.

### 3. The Render adapter needs a key (negative case)

```sh
make build && ./bin/writ serve -upstream-preset render; echo "exit=$?"
```

Expected: `writ: upstream render credentials: environment variable RENDER_API_KEY is not set`
and `exit=1`.

### 4. Start all servers

```sh
make start && make status
```

Expected: four `waiting for ... ok` lines and four containers, including
`writ-rendersim-1` (8091) and `writ-gateway-render-1` (8791).

### 5. Set up shell variables

```sh
RG=http://localhost:8791/mcp
RS=http://localhost:8091/mcp
H=(-H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream')
INIT='{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"curl","version":"0"}}}'
```

Expected: no output.

### 6. The simulator rejects callers without the key (negative case)

```sh
curl -s -w ' [%{http_code}]\n' "$RS" "${H[@]}" -d "$INIT"
```

Expected: `{"error":"unauthorized: missing or invalid Render API key"}` and
`[401]` on the next line.

### 7. Through the gateway, the same request works with no key

```sh
SID=$(curl -s -D - -o /dev/null "$RG" "${H[@]}" -d "$INIT" | awk 'tolower($1)=="mcp-session-id:" {print $2}' | tr -d '\r'); echo "SID=$SID"
curl -s -o /dev/null -w '%{http_code}\n' "$RG" "${H[@]}" -H "Mcp-Session-Id: $SID" -d '{"jsonrpc":"2.0","method":"notifications/initialized"}'
```

Expected: `SID=<random id>`, then `202`. Your curl sent no `Authorization`
header; the gateway added the key on the way to the simulator.

### 8. All 53 Render tools are available

```sh
curl -s "$RG" "${H[@]}" -H "Mcp-Session-Id: $SID" -d '{"jsonrpc":"2.0","id":2,"method":"tools/list"}' | jq '.result.tools | length'
./bin/mcpprobe -url "$RG" tools | grep -E '^(TOOL|list_services|trigger_deploy|update_environment_variables) '
```

Expected: `53`, then a table showing `list_services` read-only and
`trigger_deploy` and `update_environment_variables` destructive.

### 9. Read: list the services

```sh
curl -s "$RG" "${H[@]}" -H "Mcp-Session-Id: $SID" -d '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_services","arguments":{}}}' | jq -r '.result.content[0].text | fromjson | .[] | "\(.id)  \(.environmentId)"'
```

Expected: the three services and their environments from the table above.

### 10. Write: trigger a deploy

```sh
curl -s "$RG" "${H[@]}" -H "Mcp-Session-Id: $SID" -d '{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"trigger_deploy","arguments":{"serviceId":"srv-sim-staging-api"}}}' | jq -c '.result.content[0].text | fromjson | {id, status, trigger}'
```

Expected: `{"id":"dep-sim-staging-api-2","status":"created","trigger":"api"}`.

### 11. Secret values are not echoed back

```sh
curl -s "$RG" "${H[@]}" -H "Mcp-Session-Id: $SID" -d '{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"update_environment_variables","arguments":{"serviceId":"srv-sim-staging-api","envVars":[{"key":"API_TOKEN","value":"hunter2"}]}}}' | jq -r '.result.content[0].text'
```

Expected: `{"keys":["API_TOKEN","LOG_LEVEL"],"serviceId":"srv-sim-staging-api"}`, with no `hunter2`.

### 12. Unsimulated tools say so (negative case)

```sh
curl -s "$RG" "${H[@]}" -H "Mcp-Session-Id: $SID" -d '{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"get_metrics","arguments":{"resourceId":"srv-sim-prod-api","metricTypes":["cpu_usage"]}}}' | jq -r '.result.content[0].text'
```

Expected: `rendersim: get_metrics is not simulated. ...`.

### 13. The key is not in the gateway's logs

```sh
docker compose logs gateway-render | grep -c rnd_sim_demo_key_not_a_secret
```

Expected: `0`.

### 14. A wrong key fails fast (negative case)

```sh
time ./bin/writ serve -upstream-preset render -upstream-url "$RS" -listen :8799 2>&1 | tail -n 1
```

This uses whatever `RENDER_API_KEY` your shell has (none, or a real one that
the simulator won't accept). Expected: either the "not set" error from step 3,
or `... rejected the gateway's credentials (HTTP 401); check the configured API key`,
within a second or two.

### 15. Optional: the real Render MCP server

Needs a Render account (the free plan works) and an API key from
https://dashboard.render.com/settings#api-keys. Prefer a key limited to
read-only permissions. In one terminal:

```sh
export RENDER_API_KEY=rnd_your_real_key
make render-real
```

In another:

```sh
./bin/mcpprobe -url http://localhost:8792/mcp tools | head -5
./bin/mcpprobe -url http://localhost:8792/mcp call list_workspaces
```

Expected: Render's real tools, and your real workspaces, with no key in the
second terminal. Stop `make render-real` with Ctrl-C.

### 16. Stop the servers

```sh
make stop
curl -s -o /dev/null -w '%{http_code}\n' "$RG"
```

Expected: `000`.

## Troubleshooting

- **Ports 8091/8791 busy:** `lsof -nP -iTCP:8791 -sTCP:LISTEN`.
- **`make render-catalog` fails:** it needs `gh auth status` to be logged in.
- **Real Render returns errors for a tool:** your key's permissions may not
  allow it. Read-only keys can't call write tools; that's the point.
