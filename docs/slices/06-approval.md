# Slice 6: Human approval

**Status:** done · **Cost:** offline · **Script:** [`scripts/validate/slice-06.sh`](../../scripts/validate/slice-06.sh)

## Goal

Let policy answer "only if a human agrees." The agent's call waits while a
person approves or denies it; nobody answering is a denial. Approvers work
from the admin plane, never the agent's endpoint, and every decision is in
the audit log.

## What shipped

| Piece | Where | Why it matters |
|---|---|---|
| Approval decisions | `policies/writ/authz.rego` | `require_approval` + `approval_timeout_seconds`; a denial always wins. `protected_action: "approve"` per upstream (default `"deny"`). 5 new Rego tests (24 total). |
| Approval store | `internal/approval` | Pending requests the call waits on; approve, deny, expire, cancel; no late approvals. |
| Admin API and page | `internal/approval/http.go`, `ui.html` | `GET /approvals`, `POST /approvals/{id}/approve|deny`, and a web page at the admin listener's `/`. JSON + `X-Writ-Approval` header required. |
| CLI | `writ approvals`, `writ approve <id>`, `writ deny <id>` | `-as` names the approver, `-comment` explains; defaults to `$WRIT_ADMIN_URL` or `http://localhost:9791`. |
| Gateway | `internal/gateway` | Parks the call, then forwards or denies. No admin listener → approval-needed calls are denied. |
| Audit | `internal/audit` | `approvalId` and `approver` on each event (migrated in place). |
| Decision record | [ADR 0009](../adr/0009-human-approval.md) | Where approval lives and why it can't be forged. |

```
agent ── trigger_deploy srv-sim-prod-api ──▶ gateway
            policy: require_approval (protected environment "production")
            ┌────────────── call waits ──────────────┐
            │  approver: writ approve apr-… -as alice │ → forwarded → ok
            │  approver: writ deny apr-… -comment …   │ → "denied by alice: …"
            │  nobody, for approval_timeout_seconds   │ → "timed out … no decision"
            └─────────────────────────────────────────┘
```

## Validate automatically

```sh
cd ~/repos/writ
make validate SLICE=6
```

Expected: `All 29 checks passed.` (about a minute; one step deliberately waits
for an 8-second timeout). The script switches Render to `approve` mode in
`policies/writ/data.json` and restores it.

## Validate by hand

Run these from `~/repos/writ` in one terminal. Waiting calls run in the
background (`&`) so you can approve them from the same shell.

### 1. Start the servers and open a session

```sh
make build && make start
RG=http://localhost:8791/mcp
H=(-H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream')
SID=$(curl -s -D - -o /dev/null "$RG" "${H[@]}" -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"curl-agent","version":"1"}}}' | awk 'tolower($1)=="mcp-session-id:" {print $2}' | tr -d '\r'); echo "SID=$SID"
DEPLOY='{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"trigger_deploy","arguments":{"serviceId":"srv-sim-prod-api"}}}'
```

Expected: `SID=<random id>`.

### 2. By default, production deploys are denied outright

```sh
curl -s "$RG" "${H[@]}" -H "Mcp-Session-Id: $SID" -d "$DEPLOY" | jq -r '.result.content[0].text'
./bin/writ approvals
```

Expected: the slice 5 denial (`... protected environment "production" ...`),
then `no pending approvals`.

### 3. Switch protected environments to "approve" with a 30-second timeout

```sh
jq '.upstreams.render.protected_action = "approve" | .upstreams.render.approval_timeout_seconds = 30' policies/writ/data.json > /tmp/writ-data.json && mv /tmp/writ-data.json policies/writ/data.json
sleep 3
```

Expected: no output. Gateways pick up the change at their next poll.

### 4. Start a production deploy; it waits

```sh
curl -s "$RG" "${H[@]}" -H "Mcp-Session-Id: $SID" -d "$DEPLOY" > /tmp/writ-call.txt &
sleep 1
./bin/writ approvals
```

Expected: one `pending` row for `trigger_deploy` from `curl-agent/1`, with
`EXPIRES IN` counting down and the protected-environment reason.

### 5. Approve it

```sh
./bin/writ approve "$(./bin/writ approvals -json | jq -r '.[0].id')" -as "$USER"
sleep 1
jq -r '.result.content[0].text | fromjson | {id, status}' /tmp/writ-call.txt
```

Expected: `apr-… trigger_deploy: approved by <you>`, then the new deploy:
`{"id": "dep-sim-prod-api-2", "status": "created"}`.

### 6. Deny one, with a comment (negative case)

```sh
curl -s "$RG" "${H[@]}" -H "Mcp-Session-Id: $SID" -d "$DEPLOY" > /tmp/writ-call.txt &
sleep 1
./bin/writ deny "$(./bin/writ approvals -json | jq -r '.[0].id')" -as "$USER" -comment "change freeze"
sleep 1
jq -r '.result.content[0].text' /tmp/writ-call.txt
```

Expected: `writ: denied by policy: approval apr-… denied by <you>: change freeze`.

### 7. Use the web page

Open http://localhost:9791/ in a browser and enter your name. Then start
another deploy:

```sh
curl -s "$RG" "${H[@]}" -H "Mcp-Session-Id: $SID" -d "$DEPLOY" > /tmp/writ-call.txt &
```

Expected: the request appears on the page within two seconds. Click
**Approve** or **Deny**; it moves to "Recent decisions". Then:

```sh
sleep 1; jq -r '.result.content[0].text' /tmp/writ-call.txt
```

### 8. A forged approval is rejected (negative case)

```sh
curl -s "$RG" "${H[@]}" -H "Mcp-Session-Id: $SID" -d "$DEPLOY" > /tmp/writ-call.txt &
sleep 1
ID=$(./bin/writ approvals -json | jq -r '.[0].id')
curl -s -w ' [%{http_code}]\n' -X POST -d 'approver=evil' "http://localhost:9791/approvals/$ID/approve"
./bin/writ approvals
```

Expected: `approve/deny requires Content-Type: application/json and the X-Writ-Approval header`
and `[403]`, and the request is still `pending`. This is what a malicious web
page could send through your browser. Let it time out in the next step.

### 9. Nobody answers: it times out (negative case)

```sh
sleep 31
jq -r '.result.content[0].text' /tmp/writ-call.txt
./bin/writ approvals -status all
```

Expected: `writ: denied by policy: approval apr-… timed out after 30s with no decision`,
then a list showing `approved`, `denied`, and `expired` requests.

### 10. The audit log records approvals and approvers

```sh
./bin/writ audit tail -url http://localhost:9791 -tool trigger_deploy -n 5
```

Expected: `ok` rows with `approved by <you> (apr-…)` in DETAIL, a `denied`
row with `denied by <you>: change freeze`, and a `denied` row that timed out.

### 11. Restore the policy and stop

```sh
git checkout policies/writ/data.json
make stop
git status --short policies/
```

Expected: no changes under `policies/`.

## Troubleshooting

- **`writ approvals` shows nothing in step 4:** the policy change hasn't
  loaded yet; wait two seconds and retry, or check
  `curl -s http://localhost:8181/status`.
- **The curl in step 4 returns immediately with a denial:** step 3 didn't
  apply; check `jq .upstreams.render policies/writ/data.json`.
- **Approving the generic gateway's calls:** use `-url http://localhost:9790`
  or `WRIT_ADMIN_URL=http://localhost:9790`.
