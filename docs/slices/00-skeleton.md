# Slice 0: Skeleton

**Status:** done · **Cost:** offline · **Script:** [`scripts/validate/slice-00.sh`](../../scripts/validate/slice-00.sh)

## Goal

A runnable foundation every later slice builds on: a Go module, CI, a fake
upstream MCP server that exercises every tool class Writ must reason about, a
small MCP client for checking things by hand, and Docker start/stop.

## What shipped

| Piece | Where | Why it matters |
|---|---|---|
| Fake upstream MCP server | `cmd/fakemcp`, `internal/fakeupstream` | Offline stand-in for real upstreams. Has a read-only, a write, a destructive, and an unannotated tool. |
| `mcpprobe` | `cmd/mcpprobe` | Lists tools and calls them over stdio or HTTP without an LLM or Node.js. |
| Docker | `Dockerfile`, `docker-compose.yml` | `make start` / `make stop` run the servers. |
| CI | `.github/workflows/ci.yml` | Vet, race tests, lint, and this slice's validation script. |
| Decisions | `docs/adr/0001`–`0004` | Go + MCP SDK, adapter seam, local-first validation, open core. |

The fake upstream's tools:

| Tool | Read-only | Destructive | Purpose in later slices |
|---|---|---|---|
| `list_items` | true | – | Allowed in read-only mode |
| `get_item` | true | – | Allowed in read-only mode |
| `create_item` | false | false | A plain write |
| `delete_item` | false | true | Needs approval or is denied |
| `reset_store` | – | – | Unannotated: Writ must treat it as Unknown and fail closed |

## Validate automatically

```sh
cd ~/repos/writ
make validate SLICE=0
```

Expected: every step prints its command, the output, and `PASS` lines, ending
with `All 25 checks passed.` The script starts the Docker servers and stops
them at the end. Use `KEEP_RUNNING=1 make validate SLICE=0` to leave them up.

## Validate by hand

Run these from `~/repos/writ`. Each block is self-contained and safe to paste.

### 1. Tests pass

```sh
make test
```

Expected: `ok  github.com/brian-schoonmaker/writ/internal/fakeupstream`.

### 2. The fake upstream lists its tools

```sh
make probe
```

Expected: five rows. `delete_item` shows `true` under DESTRUCTIVE, and
`reset_store` shows `-` in both columns.

### 3. A tool call over stdio works

```sh
./bin/mcpprobe -cmd ./bin/fakemcp call get_item '{"id":"item-1"}'
```

Expected: `{"id": "item-1", "name": "alpha"}`.

### 4. A failing call exits non-zero (negative case)

```sh
./bin/mcpprobe -cmd ./bin/fakemcp call get_item '{"id":"nope"}'; echo "exit=$?"
```

Expected: an `item "nope" not found` error and `exit=1`.

### 5. Start the servers in Docker

```sh
make start
make status
```

Expected: `waiting for http://localhost:8090/mcp ok`, then `writ-fakemcp-1`
`Up` on `0.0.0.0:8090->8090/tcp`. Later slices add more servers to the same
command; they show up here too. If port 8090 is busy, stop whatever holds
it (`lsof -nP -iTCP:8090 -sTCP:LISTEN`).

### 6. A plain GET is rejected (negative case)

```sh
curl -s http://localhost:8090/mcp; echo
```

Expected: `Bad Request: GET requires an Mcp-Session-Id header`. MCP over HTTP
needs a handshake first; see [curl.md](../curl.md).

### 7. Open an MCP session with curl

```sh
URL=http://localhost:8090/mcp
H=(-H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream')
SID=$(curl -s -D - -o /dev/null "$URL" "${H[@]}" -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"curl","version":"0"}}}' | awk 'tolower($1)=="mcp-session-id:" {print $2}' | tr -d '\r'); echo "SID=$SID"
curl -s -o /dev/null -w '%{http_code}\n' "$URL" "${H[@]}" -H "Mcp-Session-Id: $SID" -d '{"jsonrpc":"2.0","method":"notifications/initialized"}'
```

Expected: `SID=<random id>`, then `202`.

### 8. List tools with curl

```sh
curl -s "$URL" "${H[@]}" -H "Mcp-Session-Id: $SID" -d '{"jsonrpc":"2.0","id":2,"method":"tools/list"}' | jq -c '.result.tools[] | {name, annotations}'
```

Expected: five lines, one per tool.

### 9. Create an item with curl

```sh
curl -s "$URL" "${H[@]}" -H "Mcp-Session-Id: $SID" -d '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"create_item","arguments":{"name":"gamma"}}}' | jq -c .result.structuredContent
```

Expected: `{"id":"item-3","name":"gamma"}`.

### 10. State is shared across clients

```sh
./bin/mcpprobe -url "$URL" call list_items | jq -c '[.items[].name]'
```

Expected: `["alpha","beta","gamma"]`. `mcpprobe` opened its own session and
still sees the item curl created.

### 11. A tool error comes back in the result (negative case)

```sh
curl -s -w '\nHTTP %{http_code}\n' "$URL" "${H[@]}" -H "Mcp-Session-Id: $SID" -d '{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"get_item","arguments":{"id":"nope"}}}'
```

Expected: `"isError":true` with `item \"nope\" not found`, and `HTTP 200`. The
tool ran and failed; that is different from a protocol error.

### 12. An unknown session is rejected (negative case)

```sh
curl -s -w ' [%{http_code}]\n' "$URL" "${H[@]}" -H "Mcp-Session-Id: bogus" -d '{"jsonrpc":"2.0","id":5,"method":"tools/list"}'
```

Expected: `session not found`, with `[404]` on the next line.

### 13. Restart resets state and sessions

```sh
make restart
./bin/mcpprobe -url "$URL" call list_items | jq -c '[.items[].name]'
curl -s -w ' [%{http_code}]\n' "$URL" "${H[@]}" -H "Mcp-Session-Id: $SID" -d '{"jsonrpc":"2.0","id":6,"method":"tools/list"}'
```

Expected: `["alpha","beta"]` (gamma is gone; data is in memory), then
`session not found` and `[404]` (the new container doesn't know your old
session).

### 14. Stop the servers

```sh
make stop
curl -s -o /dev/null -w '%{http_code}\n' "$URL"
```

Expected: `000` (nothing listening).

## Troubleshooting

- **Port 8090 busy:** a local `make fake-http` is probably still running. Stop
  it with Ctrl-C, or find it with `lsof -nP -iTCP:8090 -sTCP:LISTEN`.
- **`./bin/mcpprobe: no such file`:** run `make build`.
- **`jq: command not found`:** `brew install jq`, or drop the `| jq ...` part.
