#!/usr/bin/env bash
# Slice 6: human approval.
# Human-readable version: docs/slices/06-approval.md
#
#   make validate SLICE=6
#
# Env: SKIP_GO_TEST=1 skips `go test` (CI runs it separately).
#      KEEP_RUNNING=1 leaves the Docker servers up at the end.
#
# Switches Render's protected environments from "deny" to "approve" (with a
# short timeout) by editing policies/writ/data.json, and restores it on exit.
# Refuses to run if policies/ has uncommitted changes.

. "$(dirname "$0")/lib.sh"
require go docker curl jq lsof git

DATA=policies/writ/data.json
RGW=http://localhost:8791/mcp
ADMIN=http://localhost:9791
TIMEOUT=8
TMP=$(mktemp -d)
cleanup() {
	jobs -p | xargs kill 2>/dev/null
	[ -f "$TMP/data.json" ] && cp "$TMP/data.json" "$DATA"
	rm -rf "$TMP"
}
trap cleanup EXIT

printf '%sSlice 6 validation%s\n' "$B" "$RST"

if [ -n "$(git status --porcelain -- policies/)" ]; then
	printf '%spolicies/ has uncommitted changes; commit or stash them first:%s\n' "$RED" "$RST"
	git status --short -- policies/
	exit 2
fi
cp "$DATA" "$TMP/data.json"

# deploy SERVICE: trigger a deploy and print "ok: <deploy id>" or the error.
deploy() {
	curl -s "$RGW" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
		-H "Mcp-Session-Id: $SID" \
		-d '{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"trigger_deploy","arguments":{"serviceId":"'"$1"'"}}}' |
		jq -r '.result | if .isError then .content[0].text else "ok: " + (.content[0].text | fromjson | .id) end'
}

# pending_id: wait (up to 5s) for a pending approval and print its ID.
pending_id() {
	for _ in $(seq 1 50); do
		id=$(./bin/writ approvals -json 2>/dev/null | jq -r '.[0].id // empty')
		[ -n "$id" ] && { printf '%s' "$id"; return; }
		sleep 0.1
	done
}

step "Unit tests pass (Go and Rego)"
if [ "${SKIP_GO_TEST:-0}" = 1 ]; then
	note "skipped (SKIP_GO_TEST=1)"
else
	expect_ok "go test -race ./..." "go test -race ./..."
fi

step "Binaries build and policy tests pass"
expect_ok "go build" "go build -o bin/ ./cmd/..."
out=$(run "./bin/writ policy test")
printf '%s\n' "$out" | tail -n 1 | sed 's/^/     /'
expect_contains "approval tests present" "test_protected_action_approve_requires_approval" "$out"
case "$out" in *FAIL*) fail "no policy test fails" ;; *) pass "no policy test fails" ;; esac

step "writ policy eval: protected_action \"approve\" asks for a human"
cp -R policies "$TMP/approve-policies"
jq ".upstreams.render.protected_action = \"approve\" | .upstreams.render.approval_timeout_seconds = $TIMEOUT" "$DATA" >"$TMP/approve-policies/writ/data.json"
prod='[{"type":"service","id":"srv-1","name":"api","environmentId":"evm-sim-production","resolved":true}]'
show "./bin/writ policy eval -dir <copy with protected_action=approve> -tool trigger_deploy -class destructive -resources '$prod'"
out=$(./bin/writ policy eval -dir "$TMP/approve-policies" -tool trigger_deploy -class destructive -resources "$prod")
printf '     %s\n' "$(printf '%s' "$out" | jq -c '{allow, require_approval, approval_timeout}')"
expect_eq "require_approval with an ${TIMEOUT}s timeout" "false true ${TIMEOUT}s" "$(printf '%s' "$out" | jq -r '"\(.allow) \(.require_approval) \(.approval_timeout)"')"

step "make start brings up the servers"
require_ports_free
out=$(run "make start")
expect_contains "Render gateway answered" "http://localhost:8791/healthz ok" "$out"
MCP_URL=$RGW
mcp_init >/dev/null 2>&1

step "By default, production deploys are still denied outright (no approval asked)"
out=$(deploy srv-sim-prod-api)
printf '     %s\n' "$out"
expect_contains "denied by protected environment" 'is in protected environment "production"' "$out"
expect_eq "no approval request was created" "no pending approvals" "$(./bin/writ approvals)"

step "Switch Render's protected environments to require approval (no restart)"
show "jq '.upstreams.render.protected_action = \"approve\" | .upstreams.render.approval_timeout_seconds = $TIMEOUT' $DATA"
cp "$TMP/approve-policies/writ/data.json" "$DATA"
for _ in $(seq 1 40); do
	deploy srv-sim-prod-api >"$TMP/probe" &
	probe_pid=$!
	id=$(pending_id)
	if [ -n "$id" ]; then
		./bin/writ deny "$id" -as validate -comment probe >/dev/null
		wait "$probe_pid"
		break
	fi
	wait "$probe_pid"
	sleep 0.25
done
expect_eq "policy now asks for approval" yes "$([ -n "${id:-}" ] && echo yes || echo no)"

step "Approve: the waiting call proceeds"
show "deploy srv-sim-prod-api &   # waits"
deploy srv-sim-prod-api >"$TMP/approve.out" &
call_pid=$!
id=$(pending_id)
out=$(run "./bin/writ approvals")
printf '%s\n' "$out" | sed 's/^/     /'
expect_contains "the request lists tool, client, and reason" "trigger_deploy  render    validate/0" "$out"
out=$(run "./bin/writ approve $id -as alice")
printf '     %s\n' "$out"
wait "$call_pid"
printf '     agent saw: %s\n' "$(cat "$TMP/approve.out")"
expect_contains "the deploy was created" "ok: dep-sim-prod-api-" "$(cat "$TMP/approve.out")"
APPROVED=$id

step "Deny: the agent sees who denied it and why (negative case)"
deploy srv-sim-prod-api >"$TMP/deny.out" &
call_pid=$!
id=$(pending_id)
run "./bin/writ deny $id -as alice -comment 'change freeze'" | sed 's/^/     /'
wait "$call_pid"
printf '     agent saw: %s\n' "$(cat "$TMP/deny.out")"
expect_eq "denial names approver and comment" "writ: denied by policy: approval $id denied by alice: change freeze" "$(cat "$TMP/deny.out")"
DENIED=$id

step "Nobody answers: the call times out and is denied (negative case)"
show "deploy srv-sim-prod-api   # nobody approves"
start=$(date +%s)
out=$(deploy srv-sim-prod-api)
elapsed=$(($(date +%s) - start))
printf '     after %ss: %s\n' "$elapsed" "$out"
expect_contains "timed out" "timed out after ${TIMEOUT}s with no decision" "$out"
expect_eq "waited about the policy's timeout" yes "$([ "$elapsed" -ge $((TIMEOUT - 1)) ] && [ "$elapsed" -le $((TIMEOUT + 3)) ] && echo yes || echo no)"
EXPIRED=$(./bin/writ approvals -status expired -json | jq -r '.[-1].id')

step "Staging deploys need no approval"
expect_contains "staging deploy proceeds immediately" "ok: dep-sim-staging-api-" "$(deploy srv-sim-staging-api)"

step "Approvals can't be forged or replayed (negative cases)"
deploy srv-sim-prod-api >/dev/null &
call_pid=$!
id=$(pending_id)
show "curl -X POST -d approver=evil $ADMIN/approvals/$id/approve   # what a malicious web page could send"
code=$(curl -s -o /dev/null -w '%{http_code}' -X POST -d 'approver=evil' "$ADMIN/approvals/$id/approve")
expect_eq "cross-site form post rejected" 403 "$code"
code=$(curl -s -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -d '{"approver":"evil"}' "$ADMIN/approvals/$id/approve")
expect_eq "JSON without the X-Writ-Approval header rejected" 403 "$code"
out=$(./bin/writ approve "$id" -as "" 2>&1)
expect_contains "an approver name is required" "an approver name is required" "$out"
./bin/writ approve "$id" -as alice >/dev/null
wait "$call_pid"
out=$(./bin/writ approve "$id" -as mallory 2>&1)
expect_contains "approving twice fails" "already resolved" "$out"
out=$(./bin/writ approve "$EXPIRED" -as alice 2>&1)
expect_contains "an expired request can't be approved late" "already resolved (expired)" "$out"

step "The admin page is served on the admin listener"
headers=$(curl -s -D - -o /dev/null "$ADMIN/")
expect_contains "HTML page" "text/html" "$headers"
expect_contains "can't be framed" "X-Frame-Options: DENY" "$headers"

step "The audit log records each approval and its approver"
events=$(run "curl -s '$ADMIN/audit/events?tool=trigger_deploy&limit=20'")
row() { printf '%s' "$events" | jq -r --arg id "$1" '.events[] | select(.approvalId == $id) | "\(.outcome) \(.approver // "-")"'; }
expect_eq "approved call: ok, approver alice" "ok alice" "$(row "$APPROVED")"
expect_eq "denied call: denied, approver alice" "denied alice" "$(row "$DENIED")"
expect_eq "expired call: denied, no approver" "denied -" "$(row "$EXPIRED")"

step "Restore the policy: production deploys are denied outright again"
cp "$TMP/data.json" "$DATA"
out=""
for _ in $(seq 1 40); do
	out=$(deploy srv-sim-prod-api)
	case "$out" in *"protected environment"*) break ;; esac
	sleep 0.25
done
expect_contains "denied without asking" 'is in protected environment "production"' "$out"
expect_eq "policies/ back to its committed state" "" "$(git status --porcelain -- policies/)"

if [ "${KEEP_RUNNING:-0}" = 1 ]; then
	step "Leave the servers running"
	note "KEEP_RUNNING=1; stop them with: make stop"
else
	step "make stop removes the servers"
	run "make stop" >/dev/null
	expect_eq "Render admin API is down (000)" 000 "$(curl -s -o /dev/null -w '%{http_code}' "$ADMIN/healthz")"
fi

summary
