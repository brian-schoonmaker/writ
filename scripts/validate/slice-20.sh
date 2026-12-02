#!/usr/bin/env bash
# Slice 20: the lab's guided tour, and running the lab for a team: OIDC
# sign-in, the lab policy (who may view, edit, run, decide), decisions made
# as yourself.
# Human-readable version: docs/slices/20-lab-tour-production.md
#
#   make validate SLICE=20
#
# Needs Docker (the team-mode lab and dev IdP) and Node 22.12+.
#
# Env: SKIP_GO_TEST=1 skips `go test` (CI runs it separately).
#      KEEP_RUNNING=1 leaves the Docker servers running at the end.

. "$(dirname "$0")/lib.sh"

LAB=http://localhost:8804
API=$LAB/api/v1
IDP=http://localhost:8796
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

printf '%sSlice 20 validation%s\n' "$B" "$RST"
require go docker node npm curl jq
J=(-H 'Content-Type: application/json')

# signin EMAIL: sign in to the team-mode lab through the dev IdP, like a
# browser; the cookie jar is $TMP/EMAIL.jar.
signin() {
	local jar="$TMP/$1.jar" auth link
	auth=$(curl -s -c "$jar" -b "$jar" -o /dev/null -w '%{redirect_url}' "$LAB/auth/login?next=/scenarios")
	link=$(curl -s -c "$jar" -b "$jar" "$auth" | grep -o "href=\"/authorize/as?[^\"]*user=$(jq -rn --arg u "$1" '$u|@uri')\"" | sed -e 's/^href="//' -e 's/"$//' -e 's/&amp;/\&/g')
	curl -s -L -c "$jar" -b "$jar" -o /dev/null -w '%{url_effective}' "$IDP$link"
}
as() { local who=$1; shift; curl -s -b "$TMP/$who.jar" -c "$TMP/$who.jar" "$@"; }

step "Node 22.12 or newer"
if node -e 'const [a,b]=process.versions.node.split(".").map(Number); process.exit(a>22||(a===22&&b>=12)?0:1)'; then
	pass "node $(node --version)"
else
	fail "node $(node --version) is too old" "With nvm: nvm install && nvm use"
	summary
	exit 1
fi
[ -d web/lab/node_modules ] || expect_ok "npm ci" "cd web/lab && npm ci --no-audit --no-fund"

step "Unit tests: the lab policy, sign-in and per-route actions, the tour"
out=$(go run ./cmd/writ policy test 2>&1)
expect_contains "Rego: viewers may only view" "PASS  data.writ.lab_test.test_viewers_may_only_view" "$out"
expect_contains "Rego: others may not view" "PASS  data.writ.lab_test.test_others_may_not_view" "$out"
if [ "${SKIP_GO_TEST:-0}" = 1 ]; then
	note "go test skipped (SKIP_GO_TEST=1)"
else
	expect_ok "go test -race ./internal/labapi/... ./internal/policy/..." "go test -race ./internal/labapi/... ./internal/policy/..."
fi
(cd web/lab && npx openapi-typescript ../../internal/labapi/openapi.yaml -o "$TMP/schema.d.ts" >/dev/null 2>&1)
expect_ok "the console's API types match the OpenAPI document" "diff -q web/lab/src/api/schema.d.ts $TMP/schema.d.ts"
expect_ok "tsc (strict)" "cd web/lab && npx tsc -b"
out=$(cd web/lab && npx vitest run 2>&1); code=$?
printf '%s\n' "$out" | grep -E 'Test Files|Tests ' | sed 's/^/     /'
expect_eq "vitest passes (incl. the tour only using examples that exist)" 0 "$code"
expect_ok "build the console and writ" "cd web/lab && npm run build && cd ../.. && go build -o bin/ ./cmd/..."

step "Beyond loopback, the lab needs sign-in"
out=$(./bin/writ lab -listen 0.0.0.0:8799 2>&1); code=$?
expect_eq "refuses a public address without -oidc-issuer (exit 1)" 1 "$code"
expect_contains "and says why" "beyond loopback it needs sign-in" "$out"

step "The lab as a team runs it (Docker: :8804, dev IdP)"
require_ports_free
run "make start" >/dev/null
expect_eq "it's up" true "$(curl -s "$API/health" | jq -r .ok)"
me=$(curl -s "$API/me")
expect_eq "signed out: mode oidc, nobody" "oidc null" "$(printf '%s' "$me" | jq -r '"\(.mode) \(.user)"')"
expect_eq "the API refuses signed-out requests (401)" 401 "$(curl -s -o /dev/null -w '%{http_code}' "$API/scenarios")"
expect_contains "the console itself loads (and sends you to sign in)" '<div id="root"></div>' "$(curl -s "$LAB/scenarios")"

show "sign in as bob@example.com through the dev IdP"
expect_eq "bob signs in and lands back on /scenarios" "$LAB/scenarios" "$(signin bob@example.com)"
me=$(as bob@example.com "$API/me")
printf '     %s\n' "$(printf '%s' "$me" | jq -c '{user: .user.email, can}')"
expect_eq "bob is an operator" "true true true true" "$(printf '%s' "$me" | jq -r '.can | "\(.view) \(.edit) \(.run) \(.decide)"')"
expect_eq "bob sees the scenarios" 9 "$(as bob@example.com "$API/scenarios" | jq '.items | length')"

signin carol@example.com >/dev/null
expect_eq "carol (viewer) may view" 9 "$(as carol@example.com "$API/scenarios" | jq '.items | length')"
r=$(as carol@example.com -X POST "${J[@]}" -d '{"scenario":"scoped-tokens"}' "$API/runs")
expect_contains "but not run" "may view the lab but not run (operators only)" "$r"
signin mallory@example.net >/dev/null
expect_contains "mallory (not listed) may not even view" "isn't a lab viewer or operator" "$(as mallory@example.net "$API/scenarios")"

step "Signed in, you decide as yourself"
cat >"$TMP/run.json" <<'EOF'
{"scenarioSpec":{"apiVersion":"writ.dev/v1alpha1","kind":"Scenario","name":"by-hand","setup":"render-prod-approval",
 "steps":[{"call":{"agent":"deploy-bot","tool":"trigger_deploy","args":{"serviceId":"srv-sim-prod-api"}},"expect":{"waits":true}},
          {"human":{},"expect":{"outcome":"ok","approver":"bob@example.com"}}]}}
EOF
id=$(as bob@example.com -X POST "${J[@]}" -d @"$TMP/run.json" "$API/runs" | jq -r .id)
for _ in $(seq 1 40); do [ "$(as bob@example.com "$API/runs/$id" | jq -r '.human.call // empty')" != "" ] && break; sleep 0.25; done
expect_eq "the run waits for a person" true "$(as bob@example.com "$API/runs/$id" | jq '.human != null')"
code=$(as bob@example.com -o /dev/null -w '%{http_code}' -X POST "${J[@]}" -d '{"approve":true,"by":"alice@example.com"}' "$API/runs/$id/decisions")
expect_eq "bob can't approve as alice (403)" 403 "$code"
expect_eq "carol may not decide (403)" 403 "$(as carol@example.com -o /dev/null -w '%{http_code}' -X POST "${J[@]}" -d '{"approve":true}' "$API/runs/$id/decisions")"
expect_eq "bob approves as himself" true "$(as bob@example.com -X POST "${J[@]}" -d '{"approve":true}' "$API/runs/$id/decisions" | jq -r .accepted)"
as bob@example.com -N --max-time 30 "$API/runs/$id/events" >/dev/null
expect_eq "the run passes, approved by bob" "true bob@example.com" "$(as bob@example.com "$API/runs/$id" | jq -r '"\(.result.passed) \(.result.steps[1].call.approver)"')"
expect_eq "signing out ends the session" 401 "$(as bob@example.com -o /dev/null -w '%{http_code}' -X POST "${J[@]}" -d '{}' "$LAB/auth/logout" >/dev/null; as bob@example.com -o /dev/null -w '%{http_code}' "$API/scenarios")"
expect_contains "sign-in can't redirect to another site" "$LAB/" "$(curl -s -o /dev/null -w '%{redirect_url}' "$LAB/auth/login?next=//evil.example/x" >/dev/null; signin_next=$(curl -s -c "$TMP/r.jar" -b "$TMP/r.jar" -o /dev/null -w '%{redirect_url}' "$LAB/auth/login?next=//evil.example/x"); link=$(curl -s -c "$TMP/r.jar" -b "$TMP/r.jar" "$signin_next" | grep -o 'href="/authorize/as?[^"]*user=bob%40example.com"' | sed -e 's/^href="//' -e 's/"$//' -e 's/&amp;/\&/g'); curl -s -L -c "$TMP/r.jar" -b "$TMP/r.jar" -o /dev/null -w '%{url_effective}' "$IDP$link")"

step "Playwright: the tour, and the console signed in (operator, viewer, outsider)"
out=$(cd web/lab && npx playwright test --reporter=list 2>&1); code=$?
printf '%s\n' "$out" | grep -E '✓|✘|passed|failed' | sed 's/^/     /'
expect_eq "every browser test passes" 0 "$code"
expect_eq "none failed" 0 "$(printf '%s' "$out" | grep -c ' failed')"

if [ "${KEEP_RUNNING:-0}" = 1 ]; then
	step "Leave the servers running"
	note "KEEP_RUNNING=1; stop them with: make stop"
else
	step "make stop removes the servers"
	run "make stop" >/dev/null
	expect_eq "the team-mode lab is down (000)" 000 "$(curl -s -o /dev/null -w '%{http_code}' "$API/health")"
fi

summary
