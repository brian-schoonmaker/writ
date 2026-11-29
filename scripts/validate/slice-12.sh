#!/usr/bin/env bash
# Slice 12: least-privilege report. Compare what agents may do with what they
# did (audit log + tokens), and suggest the narrowest scopes and policy.
# Human-readable version: docs/slices/12-least-privilege-report.md
#
#   make validate SLICE=12
#
# Starts its own gateway (fresh audit log and tokens, in a temp dir) on
# :8798/:9798 in front of the Docker Render simulator, so the report is
# deterministic.
#
# Env: SKIP_GO_TEST=1 skips `go test` (CI runs it separately).
#      KEEP_RUNNING=1 leaves the Docker servers running at the end.

. "$(dirname "$0")/lib.sh"

GW=http://localhost:8798/mcp
ADMIN=http://localhost:9798
TMP=$(mktemp -d)
GW_PID=""
cleanup() {
	[ -n "$GW_PID" ] && kill "$GW_PID" 2>/dev/null
	rm -rf "$TMP"
}
trap cleanup EXIT

printf '%sSlice 12 validation%s\n' "$B" "$RST"
require go docker curl jq

issue() { ./bin/writ token issue -url "$ADMIN" -agent "$1" -scope "$2" -q; }
call() { # call TOKEN TOOL [ARGS]: print the tool's text or error
	local auth=()
	[ -n "$1" ] && auth=(-token "$1")
	./bin/mcpprobe -url "$GW" "${auth[@]}" call "$2" "${3:-{\}}" 2>&1 | jq -r '.[0].text' 2>/dev/null
}
report() { ./bin/writ report -url "$ADMIN" "$@"; }
verdict() { report -json | jq -r --arg a "$1" '.agents[] | select(.agent == $a) | .verdict'; }

step "Unit tests pass (analysis, audit paging)"
if [ "${SKIP_GO_TEST:-0}" = 1 ]; then
	note "skipped (SKIP_GO_TEST=1)"
else
	expect_ok "go test -race ./internal/privilege/... ./internal/audit/..." "go test -race ./internal/privilege/... ./internal/audit/..."
fi

step "Start the Render simulator and a fresh gateway"
expect_ok "go build" "go build -o bin/ ./cmd/..."
run "make start" >/dev/null
go run ./cmd/writ policy build -out "$TMP/bundle.tar.gz" >/dev/null
show "writ serve -upstream-preset render -listen :8798 -admin-listen 127.0.0.1:9798 (fresh audit db and tokens)"
WRIT_POLICY_BUNDLE="$TMP/bundle.tar.gz" RENDER_API_KEY=rnd_sim_demo_key_not_a_secret ./bin/writ serve \
	-upstream-preset render -upstream-url http://localhost:8091/mcp -listen :8798 \
	-audit-db "$TMP/audit.db" -admin-listen 127.0.0.1:9798 -identity-dir "$TMP" \
	-policy-config deploy/opa/local.yaml >"$TMP/gw.log" 2>&1 &
GW_PID=$!
for _ in $(seq 1 80); do curl -s -o /dev/null "$ADMIN/healthz" && break; sleep 0.25; done
expect_eq "gateway answers" ok "$(curl -s "$ADMIN/healthz")"
expect_contains "an empty log has nothing to report" "No agents with tokens or calls" "$(report)"

step "Agents with different grants do some work"
show "over-bot: render:destructive, lists services twice"
OVER=$(issue over-bot render:destructive)
call "$OVER" list_services >/dev/null
call "$OVER" list_services >/dev/null
show "right-bot: render:read, lists services"
RIGHT=$(issue right-bot render:read)
call "$RIGHT" list_services >/dev/null
show "idle-bot: two render:write tokens, does nothing"
issue idle-bot render:write >/dev/null
issue idle-bot render:write >/dev/null
show "ro-bot: render:read, tries to deploy (denied by scope)"
RO=$(issue ro-bot render:read)
expect_contains "ro-bot is denied" "(it grants: render:read)" "$(call "$RO" trigger_deploy '{"serviceId":"srv-sim-staging-api"}')"
show "an anonymous call (allowed by the dev policy)"
call "" list_services >/dev/null

step "writ report: granted vs. used, with suggestions"
out=$(run "./bin/writ report -url $ADMIN")
printf '%s\n' "$out" | sed 's/^/     /'
expect_contains "over-bot can destroy, used only read" "over-bot   destructive  read  2      0       over-privileged" "$out"
expect_contains "right-bot is right-sized" "right-bot  read         read  1      0       right-sized" "$out"
expect_contains "idle-bot is unused" "idle-bot   write        none  0      0       unused" "$out"
expect_contains "ro-bot needs review (denied by scope)" "ro-bot     read         none  1      1       needs-review" "$out"
expect_contains "suggests narrowing over-bot, with the command" "writ token issue -agent over-bot -scope render:read" "$out"
expect_contains "suggests revoking idle-bot" "writ token revoke tok_" "$out"
expect_contains "never suggests more access" "Writ won't suggest more access" "$out"
expect_contains "policy: anonymous calls happened" '"allow_anonymous": false' "$out"
expect_contains "policy: nothing wrote, make render read-only" '"upstreams": {"render": {"mode": "readonly"}}' "$out"
expect_eq "JSON for tooling" "over-privileged unused needs-review right-sized" "$(report -json | jq -r '[.agents[].verdict] | join(" ")')"

step "Follow the suggestions; the report agrees"
cmd=$(report -json | jq -r '.agents[] | select(.agent == "over-bot") | .suggestions[0].command')
old=${cmd##*revoke: }
show "${cmd%%   #*} && writ token revoke $old"
NEW=$(./bin/writ token issue -url "$ADMIN" -agent over-bot -scope render:read -q)
./bin/writ token revoke -url "$ADMIN" "$old" >/dev/null
expect_contains "over-bot's work still runs on the narrow token" "srv-sim" "$(call "$NEW" list_services)"
expect_contains "and the old token no longer works (401)" "Unauthorized" "$(./bin/mcpprobe -url "$GW" -token "$OVER" call list_services 2>&1)"
expect_eq "over-bot is now right-sized" right-sized "$(verdict over-bot)"
idle=$(report -json | jq -r '.agents[] | select(.agent == "idle-bot") | .suggestions[0].command')
show "$idle   # exactly as suggested"
out=$(./bin/$idle -url "$ADMIN")
expect_eq "both idle-bot tokens revoked" 2 "$(printf '%s\n' "$out" | grep -c '^revoked tok_.* (agent idle-bot)$')"
expect_eq "idle-bot is gone from the report" "" "$(verdict idle-bot)"

step "A real destructive call clears the read-only suggestion"
DEPLOY=$(issue deploy-bot render:destructive)
expect_eq "deploy-bot deploys staging" created "$(call "$DEPLOY" trigger_deploy '{"serviceId":"srv-sim-staging-api"}' | jq -r .status)"
out=$(report)
expect_eq "deploy-bot is right-sized" right-sized "$(verdict deploy-bot)"
expect_eq "no read-only suggestion any more" 0 "$(printf '%s' "$out" | grep -c '"mode": "readonly"')"

step "Bad input is refused (negative cases)"
expect_contains "unparseable window" "want e.g. 14d or 36h" "$(./bin/writ report -url "$ADMIN" -since soon 2>&1)"
expect_eq "window over a year: 400" 400 "$(curl -s -o /dev/null -w '%{http_code}' "$ADMIN/report/privileges?since=400d")"
expect_eq "the report is admin-API only (not on the MCP port)" 404 "$(curl -s -o /dev/null -w '%{http_code}' "http://localhost:8798/report/privileges")"

step "Stop the gateway"
kill "$GW_PID" 2>/dev/null
wait "$GW_PID" 2>/dev/null
GW_PID=""
expect_eq "gateway is down (000)" 000 "$(curl -s -o /dev/null -w '%{http_code}' "$ADMIN/healthz")"
if [ "${KEEP_RUNNING:-0}" = 1 ]; then
	note "KEEP_RUNNING=1; stop the Docker servers with: make stop"
else
	run "make stop" >/dev/null
fi

summary
