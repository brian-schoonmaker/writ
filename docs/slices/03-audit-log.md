# Slice 3: Audit log

**Status:** done · **Cost:** offline

## Goal

Record every tool call an agent makes through Writ: who (client and session),
what (tool and redacted arguments), against which upstream, how it ended, and
how long it took. Make the record readable with curl and `writ audit tail`,
keep secrets out of it, and refuse to forward calls that can't be recorded.

## What shipped

| Piece | Where | Why it matters |
|---|---|---|
| Audit middleware | `internal/audit/middleware.go` | Wraps every `tools/call`, including unknown tools. Writes before forwarding; refuses the call if it can't. |
| Redaction | `internal/audit/redact.go` | Secret-looking keys become `[REDACTED]`; long strings and blobs are bounded. |
| SQLite store | `internal/audit/sqlite.go` | One file per gateway; persists across restarts. |
| Admin API | `writ serve -admin-listen`, `GET /audit/events` | Separate from the agent-facing port; published on `127.0.0.1` only. Filters: `limit`, `after`, `tool`, `outcome`. |
| CLI | `writ audit tail` | Table or `-json`, `-f` to follow, from the admin API (`-url`) or a file (`-db`). |
| Docker | `docker-compose.yml` | Both gateways audit to named volumes. Admin APIs on 9790 (generic) and 9791 (Render). `make reset-data` deletes the logs. |
| Decision record | [ADR 0006](../adr/0006-audit-log.md) | Fail-closed, redacted, outcome-only. |

Outcomes recorded:

| Outcome | Meaning |
|---|---|
| `ok` | Upstream returned a result |
| `tool_error` | Upstream ran the tool and reported an error |
| `protocol_error` | Invalid call, e.g. unknown tool |
| `unavailable` | Gateway couldn't reach the upstream |
| `unauthorized` | Upstream rejected the gateway's credentials |
| `started` | Forwarded but not finished (e.g. gateway stopped mid-call) |

For an error, the event says what kind it was, not what the upstream said
([ADR 0024](../adr/0024-secrets-stay-put.md)).

## Automated tests

`internal/audit`, and `TestAuditTailAndVerify` in `cmd/writ`: `make test`. `make test-compose` checks that the log survives new containers.

## Validate by hand

Run these from `~/repos/writ`. Each block is safe to paste as-is.

### 1. Tests pass

```sh
make test
```

Expected: `ok` for `internal/audit` and every other package.

### 2. Start the servers

```sh
make start
docker port writ-gateway-render-1 9791
```

Expected: four `waiting for ... ok` lines, then `127.0.0.1:9791`: the admin
API is reachable only from this machine.

### 3. Set up shell variables and note where the log is now

```sh
RG=http://localhost:8791/mcp
ADMIN=http://localhost:9791
H=(-H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream')
BASE=$(curl -s -H "Authorization: Bearer $(cat .writ/admin-token)" "$ADMIN/audit/events?limit=1" | jq '.events[-1].id // 0'); echo "BASE=$BASE"
```

Expected: `BASE=<number>` (0 on a fresh install).

### 4. Open a session as a named client

```sh
SID=$(curl -s -D - -o /dev/null "$RG" "${H[@]}" -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"curl-demo","version":"1.0"}}}' | awk 'tolower($1)=="mcp-session-id:" {print $2}' | tr -d '\r'); echo "SID=$SID"
curl -s -o /dev/null -w '%{http_code}\n' "$RG" "${H[@]}" -H "Mcp-Session-Id: $SID" -d '{"jsonrpc":"2.0","method":"notifications/initialized"}'
```

Expected: `SID=<random id>`, then `202`.

### 5. Make a successful call, a call with a secret, and a probe

```sh
curl -s -o /dev/null "$RG" "${H[@]}" -H "Mcp-Session-Id: $SID" -d '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"trigger_deploy","arguments":{"serviceId":"srv-sim-staging-api"}}}'
curl -s -o /dev/null "$RG" "${H[@]}" -H "Mcp-Session-Id: $SID" -d '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"update_environment_variables","arguments":{"serviceId":"srv-sim-staging-api","envVars":[{"key":"DB_PASSWORD","value":"hunter2"}]}}}'
curl -s -o /dev/null "$RG" "${H[@]}" -H "Mcp-Session-Id: $SID" -d '{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"delete_everything","arguments":{}}}'
```

Expected: no output.

### 6. Read the audit log with curl

```sh
curl -s -H "Authorization: Bearer $(cat .writ/admin-token)" "$ADMIN/audit/events?after=$BASE" | jq -c '.events[] | {id, client, tool, outcome, args}'
```

Expected: three events from `curl-demo/1.0`:
`trigger_deploy` `ok`, `update_environment_variables` `ok` with
`"value":"[REDACTED]"`, and `delete_everything` `protocol_error`.

### 7. The secret is not stored anywhere (negative case)

```sh
curl -s -H "Authorization: Bearer $(cat .writ/admin-token)" "$ADMIN/audit/events?limit=1000" | grep -c hunter2
```

Expected: `0`.

### 8. Filter by outcome

```sh
curl -s -H "Authorization: Bearer $(cat .writ/admin-token)" "$ADMIN/audit/events?after=$BASE&outcome=protocol_error" | jq -r '.events[] | "\(.tool): \(.error)"'
```

Expected: `delete_everything: unknown tool "delete_everything"`.

### 9. Read it with writ audit tail

```sh
make build && ./bin/writ audit tail -url "$ADMIN" -n 5
```

Expected: a table with ID, TIME, UPSTREAM, CLIENT, SESSION, TOOL, OUTCOME,
MS, and ARGS columns, ending with your three calls.

### 10. Follow the log live

In a second terminal:

```sh
cd ~/repos/writ && make audit
```

Back in the first terminal:

```sh
curl -s -o /dev/null "$RG" "${H[@]}" -H "Mcp-Session-Id: $SID" -d '{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"list_services","arguments":{}}}'
```

Expected: a `list_services ok` line appears in the second terminal within a
second. Stop it with Ctrl-C.

### 11. An unreachable upstream is recorded (negative case)

```sh
docker compose stop rendersim
curl -s -o /dev/null "$RG" "${H[@]}" -H "Mcp-Session-Id: $SID" -d '{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"list_services","arguments":{}}}'
docker compose start rendersim
curl -s -H "Authorization: Bearer $(cat .writ/admin-token)" "$ADMIN/audit/events?limit=1" | jq -r '.events[0] | "\(.tool) \(.outcome)"'
```

Expected: `list_services unavailable`.

### 12. The log survives a restart

```sh
make restart
curl -s -H "Authorization: Bearer $(cat .writ/admin-token)" "$ADMIN/audit/events?after=$BASE" | jq '.events | length'
```

Expected: `5` (the three calls from step 5, step 10, and step 11).

### 13. No audit, no gateway (negative case)

```sh
./bin/writ serve -no-policy -upstream-cmd ./bin/fakemcp -audit-db /nonexistent/dir/audit.db 2>&1 | tail -n 1
```

Expected: `writ: init audit db /nonexistent/dir/audit.db: ...`. The gateway
refuses to run without a working audit log.

### 14. Stop the servers

```sh
make stop
```

The audit logs stay in Docker volumes `writ_audit-generic` and
`writ_audit-render`. To delete them: `make reset-data`.

## Troubleshooting

- **Port 9790 or 9791 busy:** `lsof -nP -iTCP:9791 -sTCP:LISTEN`.
- **Step 12 shows a different count:** you made extra calls; compare
  `curl -s -H "Authorization: Bearer $(cat .writ/admin-token)" "$ADMIN/audit/events?after=$BASE" | jq -r '.events[].tool'`.
- **`make audit` prints nothing new:** it follows the Render gateway; use
  `make audit ADMIN=http://localhost:9790` for the generic one.
