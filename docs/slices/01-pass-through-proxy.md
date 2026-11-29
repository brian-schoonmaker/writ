# Slice 1: Pass-through proxy

**Status:** done · **Cost:** offline · **Script:** [`scripts/validate/slice-01.sh`](../../scripts/validate/slice-01.sh)

## Goal

Put the Writ gateway between an agent and an MCP server without the agent or
the server noticing. The agent connects to Writ, sees exactly the upstream's
tools, and every call and result passes through unchanged. Later slices add
audit, policy, and approval at this choke point.

## What shipped

| Piece | Where | Why it matters |
|---|---|---|
| `Upstream` interface + generic adapters | `internal/upstream` | The adapter seam from [ADR 0002](../adr/0002-adapter-seam.md). `HTTP` (streamable HTTP) and `Command` (stdio) work with any MCP server. |
| Gateway core | `internal/gateway` | Mirrors upstream tools (names, schemas, annotations) and forwards calls. |
| `writ serve` | `cmd/writ` | Runs the gateway over HTTP (`-listen`) or stdio, in front of `-upstream-url` or `-upstream-cmd`. Serves `/healthz` once tools are synced. |
| Gateway in Docker | `docker-compose.yml` | `make start` now runs `fakemcp` on 8090 and the gateway on **8790**. |
| Tests | `internal/gateway/gateway_test.go` | Tool mirroring, forwarding, error paths, reconnect after restart, startup retry. |

Behavior worth knowing:

| Situation | What the agent sees |
|---|---|
| Upstream result or tool error | Passed through unchanged |
| Unknown tool | JSON-RPC protocol error `-32602` |
| Upstream down | Tool error: `writ: upstream "fake" is unavailable: ...` (the gateway stays up) |
| Upstream restarted | Nothing; the gateway reconnects and retries once. It retries only when the upstream provably never received the call (session gone, connection refused, host not found), so a tool can't run twice. |
| Upstream not up yet at gateway startup | Gateway waits with backoff (`-ready-timeout`, default 60s) |

Known limits, handled in later slices: the tool list is synced at startup
only, there is one shared upstream session, and nothing is authenticated yet.

## Validate automatically

```sh
cd ~/repos/writ
make validate SLICE=1
```

Expected: `All 32 checks passed.` The script starts the Docker servers, stops
and restarts the upstream mid-run, and stops everything at the end.

## Validate by hand

Run these from `~/repos/writ`. Each block is safe to paste as-is.

### 1. Tests pass

```sh
make test
```

Expected: `ok` for `internal/fakeupstream` and `internal/gateway`.

### 2. The writ binary builds

```sh
make build && ./bin/writ version
```

Expected: `writ 0.1.0`.

### 3. writ serve needs an upstream (negative case)

```sh
./bin/writ serve; echo "exit=$?"
```

Expected: `writ: one of -upstream-url, -upstream-cmd, or -upstream-preset is required`
and `exit=1`.

### 4. Over stdio, the gateway shows the upstream's tools

```sh
./bin/mcpprobe -cmd "./bin/writ serve -upstream-cmd ./bin/fakemcp" tools 2>/dev/null
```

Expected: the same five-row table as `make probe`. Here `mcpprobe` spawns the
gateway, and the gateway spawns `fakemcp`.

### 5. Start both servers in Docker

```sh
make start && make status
```

Expected: `waiting for http://localhost:8090/mcp ok`,
`waiting for http://localhost:8790/healthz ok`, and containers
`writ-fakemcp-1` (8090) and `writ-gateway-1` (8790) up. From slice 2 on you
also see the Render pair (8091, 8791).

### 6. The gateway's health check answers

```sh
curl -s http://localhost:8790/healthz
```

Expected: `ok`.

### 7. Set up shell variables

```sh
GW=http://localhost:8790/mcp
UP=http://localhost:8090/mcp
H=(-H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream')
```

Expected: no output.

### 8. The gateway identifies itself as writ

```sh
curl -s "$GW" "${H[@]}" -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"curl","version":"0"}}}' | jq -c .result.serverInfo
```

Expected: `{"name":"writ","version":"0.1.0"}`. The agent talks to Writ, not
directly to the upstream.

### 9. Open a session with the gateway

```sh
SID=$(curl -s -D - -o /dev/null "$GW" "${H[@]}" -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"curl","version":"0"}}}' | awk 'tolower($1)=="mcp-session-id:" {print $2}' | tr -d '\r'); echo "SID=$SID"
curl -s -o /dev/null -w '%{http_code}\n' "$GW" "${H[@]}" -H "Mcp-Session-Id: $SID" -d '{"jsonrpc":"2.0","method":"notifications/initialized"}'
```

Expected: `SID=<random id>`, then `202`.

### 10. The tool list matches the upstream's exactly

```sh
diff <(./bin/mcpprobe -url "$GW" tools) <(./bin/mcpprobe -url "$UP" tools) && echo identical
```

Expected: `identical`.

### 11. A write through the gateway lands on the upstream

```sh
curl -s "$GW" "${H[@]}" -H "Mcp-Session-Id: $SID" -d '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"create_item","arguments":{"name":"gamma"}}}' | jq -c .result.structuredContent
./bin/mcpprobe -url "$UP" call list_items | jq -c '[.items[].name]'
```

Expected: `{"id":"item-3","name":"gamma"}` from the gateway, then
`["alpha","beta","gamma"]` read directly from the upstream.

### 12. Upstream tool errors pass through (negative case)

```sh
curl -s "$GW" "${H[@]}" -H "Mcp-Session-Id: $SID" -d '{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"get_item","arguments":{"id":"nope"}}}' | jq -c .result
```

Expected: `{"content":[{"type":"text","text":"item \"nope\" not found"}],"isError":true}`.

### 13. An unknown tool is a protocol error (negative case)

```sh
curl -s "$GW" "${H[@]}" -H "Mcp-Session-Id: $SID" -d '{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"drop_database","arguments":{}}}' | jq -c .error
```

Expected: `{"code":-32602,"message":"unknown tool \"drop_database\""}`.

### 14. Stop the upstream; the gateway reports it clearly (negative case)

```sh
docker compose stop fakemcp
curl -s "$GW" "${H[@]}" -H "Mcp-Session-Id: $SID" -d '{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"list_items","arguments":{}}}' | jq -r '.result.content[0].text'
curl -s http://localhost:8790/healthz
```

Expected: `writ: upstream "fake" is unavailable: ...` (the rest explains why),
then `ok`: the gateway itself is still up.

### 15. Start the upstream; the same session recovers

```sh
docker compose start fakemcp && sleep 1
curl -s "$GW" "${H[@]}" -H "Mcp-Session-Id: $SID" -d '{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"list_items","arguments":{}}}' | jq -c '[.result.structuredContent.items[].name]'
```

Expected: `["alpha","beta"]`. Your gateway session kept working; the gateway
reconnected to the restarted upstream (whose in-memory data reset).

### 16. The gateway logged what happened

```sh
docker compose logs --no-log-prefix gateway | grep -E 'connected to upstream|reconnecting|unavailable|forwarded' | cut -c1-160
```

Expected: `connected to upstream` (startup), `forwarded` lines for your calls,
`upstream session lost; reconnecting`, `upstream unavailable`, and a second
`connected to upstream` after the restart.

### 17. Optional: point Claude Code at the gateway

Not covered by the script, because it changes your Claude Code config.

```sh
claude mcp add --transport http writ-local http://localhost:8790/mcp
```

Then in a new `claude` session, ask: "Use writ-local to list the items." The
answer should include `alpha` and `beta`, and step 16's log command shows a
`forwarded ... tool=list_items` line. Remove it afterwards:

```sh
claude mcp remove writ-local
```

### 18. Stop the servers

```sh
make stop
curl -s -o /dev/null -w '%{http_code}\n' "$GW"
```

Expected: `000`.

## Troubleshooting

- **Port 8790 or 8090 busy:** find the process with
  `lsof -nP -iTCP:8790 -sTCP:LISTEN` and stop it. The gateway uses 8790
  because 8080 is commonly taken.
- **`session not found` from the gateway:** the gateway restarted (for example
  after `make restart`). Re-run step 9.
- **Step 15 still shows "unavailable":** the upstream needs a moment; run the
  curl again.
