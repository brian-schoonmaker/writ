# Slice 6: Human approval

**Status:** done · **Cost:** offline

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
| Admin API | `internal/adminapi` | `GET /approvals`, `POST /approvals/{id}/approve\|deny`. Needs the admin token; the approver policy applies. Read-only on a gateway with an approvals site ([slice 11](11-approver-experience.md)). |
| CLI | `writ approvals`, `writ approve <id>`, `writ deny <id>` | `-as` names the approver, `-comment` explains; defaults to `$WRIT_ADMIN_URL` or `http://localhost:9791`. |
| Gateway | `internal/gateway` | Parks the call, then forwards or denies. No admin listener → approval-needed calls are denied. |
| Audit | `internal/audit` | `approvalId` and `approver` on each event (migrated in place). |
| Decision record | [ADR 0009](../adr/0009-human-approval.md) | Where approval lives and why it can't be forged. |

```
agent ── trigger_deploy srv-sim-prod-api ──▶ gateway
            policy: require_approval (protected environment "production")
            ┌────────────── call waits ──────────────┐
            │  approver: writ approve apr-… -as bob@… │ → forwarded → ok
            │  approver: writ deny apr-… -as bob@…    │ → "denied by bob@…: …"
            │  nobody, for approval_timeout_seconds   │ → "timed out … no decision"
            └─────────────────────────────────────────┘
```

## Automated tests

`internal/approval`, `internal/gateway`, `internal/adminapi`, `scenarios/02`–`04` and `11`, and `TestDecideFromTheCommandLine` in `cmd/writ`: `make test`.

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

This gateway has an approvals site (slice 11), so that's where people decide.
Open <http://localhost:8795/>, sign in as **bob@example.com**, open the
request, and click **Approve**. Then:

```sh
jq -r '.result.content[0].text | fromjson | {id, status}' /tmp/writ-call.txt
```

Expected: the new deploy, `{"id": "dep-sim-prod-api-2", "status": "created"}`.

### 6. Deny one, with a comment (negative case)

```sh
curl -s "$RG" "${H[@]}" -H "Mcp-Session-Id: $SID" -d "$DEPLOY" > /tmp/writ-call.txt &
```

On the site, open the new request, type `change freeze`, and click **Deny**.

```sh
jq -r '.result.content[0].text' /tmp/writ-call.txt
```

Expected: `writ: denied by policy: approval apr-… denied by bob@example.com: change freeze`.

### 7. Nobody can approve around the site (negative cases)

```sh
curl -s "$RG" "${H[@]}" -H "Mcp-Session-Id: $SID" -d "$DEPLOY" > /tmp/writ-call.txt &
sleep 1
ID=$(./bin/writ approvals -json | jq -r '.[0].id')
curl -s -w ' [%{http_code}]\n' -X POST -d '{"approver":"bob@example.com"}' "http://localhost:9791/approvals/$ID/approve"
./bin/writ approve "$ID" -as bob@example.com
./bin/writ approvals
```

Expected: `[401]` without the admin token; `decide this request on the
gateway's approvals site` with it; and the request is still `pending`. Let it
time out in the next step.

A gateway without a site takes decisions from `writ approve <id> -as EMAIL`,
where the policy's approver list and the two-person rule still apply.

### 8. Nobody answers: it times out (negative case)

```sh
sleep 31
jq -r '.result.content[0].text' /tmp/writ-call.txt
./bin/writ approvals -status all
```

Expected: `writ: denied by policy: approval apr-… timed out after 30s with no decision`,
then a list showing `approved`, `denied`, and `expired` requests.

### 9. The audit log records approvals and approvers

```sh
./bin/writ audit tail -url http://localhost:9791 -tool trigger_deploy -n 5
```

Expected: `ok` rows with `approved by bob@example.com (apr-…)` in DETAIL, a `denied`
row with `denied by bob@example.com: change freeze`, and a `denied` row that timed out.

### 10. Restore the policy and stop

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
