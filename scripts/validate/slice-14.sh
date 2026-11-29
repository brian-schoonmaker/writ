#!/usr/bin/env bash
# Slice 14: make demo, the single-tenant dashboard, and the Render Blueprint.
# Human-readable version: docs/slices/14-demo-dashboard-blueprint.md
#
#   make validate SLICE=14
#
# Env: SKIP_GO_TEST=1 skips `go test` (CI runs it separately).
#      KEEP_RUNNING=1 leaves the Docker servers running at the end.

. "$(dirname "$0")/lib.sh"

SITE=http://localhost:8795
IDP=http://localhost:8796
TMP=$(mktemp -d)
cleanup() {
	docker rm -f writ-blueprint >/dev/null 2>&1
	rm -rf "$TMP"
}
trap cleanup EXIT

printf '%sSlice 14 validation%s\n' "$B" "$RST"
require go docker curl jq

signin() {
	local jar="$TMP/$1.jar" login auth link
	login=$(curl -s -c "$jar" -b "$jar" -o /dev/null -w '%{redirect_url}' "$SITE$2")
	auth=$(curl -s -c "$jar" -b "$jar" -o /dev/null -w '%{redirect_url}' "$login")
	link=$(curl -s -c "$jar" -b "$jar" "$auth" | grep -o "href=\"/authorize/as?[^\"]*user=$(jq -rn --arg u "$1" '$u|@uri')\"" | sed -e 's/^href="//' -e 's/"$//' -e 's/&amp;/\&/g')
	curl -s -L -c "$jar" -b "$jar" -o "$TMP/$1.html" -w '%{http_code}' "$IDP$link"
}

step "Unit tests pass (dashboard, viewer policy, Blueprint)"
if [ "${SKIP_GO_TEST:-0}" = 1 ]; then
	note "skipped (SKIP_GO_TEST=1)"
else
	expect_ok "go test -race (approvalweb, policy, privilege, rendersim, tools/blueprint)" "go test -race ./internal/approvalweb/... ./internal/policy/... ./internal/privilege/... ./internal/rendersim/... ./tools/blueprint/..."
fi
out=$(go run ./cmd/writ policy test 2>&1)
expect_contains "dashboard Rego tests pass" "PASS  data.writ.dashboard_test.test_others_cannot" "$out"

step "make demo runs the whole story"
show "DEMO_PAUSE=0 make demo"
DEMO_PAUSE=0 make demo >"$TMP/demo.out" 2>&1
code=$?
grep -E '^━━' "$TMP/demo.out" | sed 's/^/     /'
expect_eq "demo exits cleanly" 0 "$code"
demo=$(cat "$TMP/demo.out")
expect_contains "act 1: scoped tokens issued" "deploy-bot  alice  render:destructive" "$demo"
expect_contains "act 2: a read-only agent can't deploy" "(it grants: render:read)" "$demo"
expect_contains "act 2: staging deploy allowed" "→ created dep-sim-staging-api-" "$demo"
expect_contains "act 2: production is protected" 'is in protected environment "production"' "$demo"
expect_contains "act 3: approvers are notified with a link" "|Review request apr-" "$demo"
expect_contains "act 3: approved via SSO, the deploy runs" "→ created dep-sim-prod-api-" "$demo"
expect_contains "act 4: the audit log names the approver" "approved by bob@example.com" "$demo"
expect_contains "act 5: the report finds greedy-bot" "greedy-bot  destructive  read" "$demo"
expect_contains "act 6: a short-lived key dies" "16 seconds later: 401" "$demo"
expect_contains "act 7: the dashboard counts calls" "Calls, last 24h" "$demo"
expect_eq "the demo restored the policy" "" "$(git status --porcelain -- policies/)"

step "The dashboard: approvers only, signed in with SSO"
expect_eq "signed out: sent to sign in" "302 $SITE/login?next=%2Fdashboard" "$(curl -s -o /dev/null -w '%{http_code} %{redirect_url}' "$SITE/dashboard")"
expect_eq "bob (an approver) sees it" 200 "$(signin bob@example.com /dashboard)"
html=$(cat "$TMP/bob@example.com.html")
calls=$(printf '%s' "$html" | grep -o 'Calls, last 24h</div><div class="big">[0-9]*' | grep -o '[0-9]*$')
note "calls in the last 24h: $calls"
expect_eq "tiles show real numbers" yes "$([ -n "$calls" ] && [ "$calls" -gt 0 ] && echo yes || echo no)"
expect_contains "the least-privilege report is on it" "greedy-bot" "$html"
expect_contains "with its suggestion" "writ token issue -agent greedy-bot -scope render:read" "$html"
expect_contains "the upstream credential (by fingerprint)" "env RENDER_API_KEY" "$html"
expect_eq "and never the credential itself" 0 "$(printf '%s' "$html" | grep -c rnd_)"
expect_contains "recent calls name the approver" "bob@example.com" "$html"
expect_eq "mallory (not an approver) is refused (403)" 403 "$(signin mallory@example.net /dashboard)"
expect_contains "with the reason" "can&#39;t view its dashboard" "$(cat "$TMP/mallory@example.net.html")"

step "The Render Blueprint is valid and boots as written"
bp=$(go run ./tools/blueprint render.yaml)
printf '%s' "$bp" | jq -c '.services[] | {type, name, runtime, plan}' | sed 's/^/     /'
expect_eq "one free Docker web service" "web docker free" "$(printf '%s' "$bp" | jq -r '.services[0] | "\(.type) \(.runtime) \(.plan)"')"
CMD=$(printf '%s' "$bp" | jq -r '.services[0].dockerCommand')
envs=$(printf '%s' "$bp" | jq -r '.services[0].envVars[] | "-e \(.key)=\(.value)"' | tr '\n' ' ')
run "docker build -q -t writ:dev ." >/dev/null
show "docker run writ:dev $CMD   # exactly the Blueprint's command and env"
# Word-split like Render does (no shell in the image).
# shellcheck disable=SC2086
docker run -d --name writ-blueprint -p 127.0.0.1:8800:10000 $envs writ:dev $CMD >/dev/null
for _ in $(seq 1 40); do curl -s -o /dev/null http://localhost:8800/healthz && break; sleep 0.25; done
expect_eq "health check passes ($(printf '%s' "$bp" | jq -r '.services[0].healthCheckPath'))" ok "$(curl -s http://localhost:8800/healthz)"
expect_contains "the baked-in policy loaded" "policy enabled" "$(docker logs writ-blueprint 2>&1)"
out=$(./bin/mcpprobe -url http://localhost:8800/mcp call list_services 2>&1 | jq -r '.[0].text | fromjson | length')
expect_eq "the simulator runs inside (3 services)" 3 "$out"
out=$(./bin/mcpprobe -url http://localhost:8800/mcp call trigger_deploy '{"serviceId":"srv-sim-prod-api"}' 2>/dev/null | jq -r '.[0].text')
expect_contains "and policy still protects production" 'is in protected environment "production"' "$out"
expect_eq "only the MCP port is exposed (admin API stays on the container's loopback)" "10000/tcp" "$(docker port writ-blueprint | cut -d' ' -f1 | sort -u | xargs)"
docker rm -f writ-blueprint >/dev/null

if [ "${KEEP_RUNNING:-0}" = 1 ]; then
	step "Leave the servers running"
	note "KEEP_RUNNING=1; stop them with: make stop"
else
	step "make stop removes the servers"
	run "make stop" >/dev/null
	expect_eq "approvals site is down (000)" 000 "$(curl -s -o /dev/null -w '%{http_code}' "$SITE/healthz")"
fi

summary
