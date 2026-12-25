# Talking to an MCP server with curl

MCP's streamable HTTP transport is JSON-RPC over `POST`. A bare
`curl http://localhost:8090/mcp` is a `GET`, which the server only accepts on
an existing session (to open a server-to-client event stream), so it answers:

```
Bad Request: GET requires an Mcp-Session-Id header
```

A session takes three requests: `initialize`, then the `initialized`
notification, then any number of calls carrying the `Mcp-Session-Id` header
the server returned.

## Start the server

```sh
make start    # gateway at :8790, fake upstream at :8090 (make stop when done)
```

The examples use the fake upstream. Set `URL=http://localhost:8790/mcp` to
talk to the Writ gateway instead; the requests are identical.

## Setup (once per shell)

Works in zsh and bash. `jq` is optional and only pretty-prints.

```sh
URL=http://localhost:8090/mcp
H=(-H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream')
```

## 1. Initialize and capture the session ID

```sh
SID=$(curl -s -D - -o /dev/stderr "$URL" "${H[@]}" \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"curl","version":"0"}}}' \
  | awk 'tolower($1)=="mcp-session-id:" {print $2}' | tr -d '\r'); echo; echo "SID=$SID"
```

Expected: the server's `initialize` result on one line, then `SID=<random id>`.

## 2. Send the initialized notification

```sh
curl -s -o /dev/null -w '%{http_code}\n' "$URL" "${H[@]}" -H "Mcp-Session-Id: $SID" \
  -d '{"jsonrpc":"2.0","method":"notifications/initialized"}'
```

Expected: `202`.

## 3. Make calls

List tools (name and hints only):

```sh
curl -s "$URL" "${H[@]}" -H "Mcp-Session-Id: $SID" \
  -d '{"jsonrpc":"2.0","id":2,"method":"tools/list"}' \
  | jq -c '.result.tools[] | {name, annotations}'
```

Call a tool:

```sh
curl -s "$URL" "${H[@]}" -H "Mcp-Session-Id: $SID" \
  -d '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"get_item","arguments":{"id":"item-1"}}}' | jq
```

## Reading results

- Success: `.result.structuredContent` holds the typed output.
- **Tool error** (the tool ran and failed): HTTP 200 with
  `.result.isError: true` and the message in `.result.content[0].text`. This
  is what an LLM sees and can recover from.
- **Protocol error** (bad method, bad params): `.error` instead of `.result`.
- **Unknown or expired session**: HTTP 404 `session not found`. Run step 1
  again.

## Notes

- `fakemcp` responds with plain `application/json`. Servers that stream
  return `text/event-stream` instead, with the same JSON on a `data:` line;
  pipe through `sed -n 's/^data: //p'` before `jq`.
- From slice 7 the Writ gateway requires a bearer token; add
  `-H "Authorization: Bearer $TOKEN"` to every request.

## The admin API

Tokens, approvals, and the audit log are on another port, and every request
needs the gateway's admin token. `make start` keeps it in `.writ/admin-token`:

```sh
curl -s -H "Authorization: Bearer $(cat .writ/admin-token)" http://localhost:9791/audit/events?limit=3 | jq
```
