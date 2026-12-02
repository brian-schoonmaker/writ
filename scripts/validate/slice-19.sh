#!/usr/bin/env bash
# Slice 19: deciding waiting calls by hand (human steps), comparing setups,
# and a structured policy editor in the lab console.
# Human-readable version: docs/slices/19-lab-compare-approvals.md
#
#   make validate SLICE=19
#
# Needs Node 22.12+ (with nvm: nvm install && nvm use). No Docker.
#
# Env: SKIP_GO_TEST=1 skips `go test` (CI runs it separately).

. "$(dirname "$0")/lib.sh"

LAB=http://localhost:8799
API=$LAB/api/v1
TMP=$(mktemp -d)
LAB_PID=""
cleanup() {
	[ -n "$LAB_PID" ] && kill "$LAB_PID" 2>/dev/null
	rm -rf "$TMP"
}
trap cleanup EXIT

printf '%sSlice 19 validation%s\n' "$B" "$RST"
require go node npm curl jq
J=(-H 'Content-Type: application/json')

step "Node 22.12 or newer"
if node -e 'const [a,b]=process.versions.node.split(".").map(Number); process.exit(a>22||(a===22&&b>=12)?0:1)'; then
	pass "node $(node --version)"
else
	fail "node $(node --version) is too old" "With nvm: nvm install && nvm use"
	summary
	exit 1
fi
[ -d web/lab/node_modules ] || expect_ok "npm ci" "cd web/lab && npm ci --no-audit --no-fund"

step "Unit tests: human steps (engine, API), compare and policy logic (console)"
if [ "${SKIP_GO_TEST:-0}" = 1 ]; then
	note "go test skipped (SKIP_GO_TEST=1)"
else
	expect_ok "go test -race ./internal/lab/... ./internal/labapi/..." "go test -race ./internal/lab/... ./internal/labapi/..."
fi
(cd web/lab && npx openapi-typescript ../../internal/labapi/openapi.yaml -o "$TMP/schema.d.ts" >/dev/null 2>&1)
expect_ok "the console's API types match the OpenAPI document" "diff -q web/lab/src/api/schema.d.ts $TMP/schema.d.ts"
expect_ok "tsc (strict)" "cd web/lab && npx tsc -b"
out=$(cd web/lab && npx vitest run 2>&1); code=$?
printf '%s\n' "$out" | grep -E 'Test Files|Tests ' | sed 's/^/     /'
expect_eq "vitest passes" 0 "$code"
expect_ok "build the console and writ" "cd web/lab && npm run build && cd ../.. && go build -o bin/ ./cmd/..."

step "A person decides a waiting call (over the API, as the console does)"
require_ports_free 8799
cp -R scenarios "$TMP/ws"
./bin/writ lab -dir "$TMP/ws" >"$TMP/lab.log" 2>&1 &
LAB_PID=$!
for _ in $(seq 1 40); do curl -s -o /dev/null "$API/health" && break; sleep 0.25; done
cat >"$TMP/by-hand.json" <<'EOF'
{"apiVersion":"writ.dev/v1alpha1","kind":"Scenario","name":"by-hand","setup":"render-prod-approval",
 "steps":[{"name":"deploy","call":{"agent":"deploy-bot","tool":"trigger_deploy","args":{"serviceId":"srv-sim-prod-api"}},"expect":{"waits":true}},
          {"human":{"prompt":"Ship v2 to production?"},"expect":{"outcome":"ok","approver":"bob@example.com"}}]}
EOF
expect_eq "save a scenario with a human step" 201 "$(curl -s -o /dev/null -w '%{http_code}' -X PUT "${J[@]}" -d @"$TMP/by-hand.json" "$API/scenarios/by-hand")"
expect_contains "it's a file" "human:" "$(cat "$TMP/ws/by-hand.yaml")"
id=$(curl -s -X POST "$API/runs" "${J[@]}" -d '{"scenario":"by-hand"}' | jq -r .id)
for _ in $(seq 1 40); do [ "$(curl -s "$API/runs/$id" | jq -r '.human.prompt // empty')" != "" ] && break; sleep 0.25; done
run=$(curl -s "$API/runs/$id")
show "curl -s $API/runs/$id | jq .human"
printf '%s' "$run" | jq -c '.human | {prompt, call, tool: .approval.tool, agent: .approval.agent, onBehalfOf: .approval.onBehalfOf}' | sed 's/^/     /'
expect_eq "the run waits for a person, saying what for" "Ship v2 to production? trigger_deploy alice" "$(printf '%s' "$run" | jq -r '.human | "\(.prompt) \(.approval.tool) \(.approval.onBehalfOf)"')"
decide() { curl -s -X POST "$API/runs/$id/decisions" "${J[@]}" -d "{\"approve\":true,\"by\":\"$1\",\"comment\":\"${2:-}\"}"; }
show "curl -X POST $API/runs/$id/decisions -d '{\"approve\":true,\"by\":\"mallory@example.net\"}'"
r=$(decide mallory@example.net)
expect_eq "mallory isn't accepted" false "$(printf '%s' "$r" | jq -r .accepted)"
expect_contains "and is told why" "is not an approver" "$(printf '%s' "$r" | jq -r '.refused[0]')"
expect_contains "alice can't approve her own agent's call" "two-person rule" "$(decide alice@example.com | jq -r '.refused[0]')"
expect_eq "bob's decision is accepted" true "$(decide bob@example.com 'checked' | jq -r .accepted)"
curl -sN --max-time 30 "$API/runs/$id/events" >/dev/null
run=$(curl -s "$API/runs/$id")
expect_eq "the run passes" true "$(printf '%s' "$run" | jq -r .result.passed)"
expect_eq "the deploy ran, approved by bob, sealed in the audit log" "ok bob@example.com 1" "$(printf '%s' "$run" | jq -r '.result.steps[1].call | "\(.outcome) \(.approver) \(.event.seq)"')"
expect_eq "the refusals are part of the result" 2 "$(printf '%s' "$run" | jq '.result.steps[1].refused | length')"
expect_eq "nothing left to decide: 409" 409 "$(curl -s -o /dev/null -w '%{http_code}' -X POST "${J[@]}" -d '{"approve":true,"by":"bob@example.com"}' "$API/runs/$id/decisions")"
out=$(./bin/writ scenario run "$TMP/ws/by-hand.yaml" 2>&1)
expect_contains "from the command line, a human step says to use the console" "run the scenario in the lab console" "$out"
kill "$LAB_PID" 2>/dev/null
LAB_PID=""

step "Playwright: decide in the browser, compare setups, edit policy settings"
out=$(cd web/lab && npx playwright test --reporter=list 2>&1); code=$?
printf '%s\n' "$out" | grep -E '✓|✘|passed|failed' | sed 's/^/     /'
expect_eq "every browser test passes" 0 "$code"
expect_eq "none failed" 0 "$(printf '%s' "$out" | grep -c " failed")"

summary
