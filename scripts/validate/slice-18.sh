#!/usr/bin/env bash
# Slice 18: the lab's web console. React + TypeScript (web/lab), typed from
# the API's OpenAPI document, built into internal/labui/dist and embedded in
# the writ binary. Tested with Vitest (components, logic) and Playwright (a
# real browser against a real `writ lab`).
# Human-readable version: docs/slices/18-lab-console.md
#
#   make validate SLICE=18
#
# Needs Node 22.12+ (with nvm: nvm install && nvm use). No Docker.

. "$(dirname "$0")/lib.sh"

LAB=http://localhost:8799
TMP=$(mktemp -d)
LAB_PID=""
cleanup() {
	[ -n "$LAB_PID" ] && kill "$LAB_PID" 2>/dev/null
	rm -rf "$TMP"
}
trap cleanup EXIT

printf '%sSlice 18 validation%s\n' "$B" "$RST"
require go node npm curl jq

step "Node 22.12 or newer"
v=$(node --version)
if node -e 'const [a,b]=process.versions.node.split(".").map(Number); process.exit(a>22||(a===22&&b>=12)?0:1)'; then
	pass "node $v"
else
	fail "node $v is too old" "The console's tools need Node 22.12+. With nvm: nvm install && nvm use"
	summary
	exit 1
fi
if [ ! -d web/lab/node_modules ]; then
	expect_ok "install the console's dependencies (npm ci)" "cd web/lab && npm ci --no-audit --no-fund"
fi

step "The console's API types match the OpenAPI document"
(cd web/lab && npx openapi-typescript ../../internal/labapi/openapi.yaml -o "$TMP/schema.d.ts" >/dev/null 2>&1)
expect_ok "src/api/schema.d.ts is up to date (else: npm run gen:api)" "diff -q web/lab/src/api/schema.d.ts $TMP/schema.d.ts"

step "Typecheck, unit tests, build"
expect_ok "tsc (strict)" "cd web/lab && npx tsc -b"
out=$(cd web/lab && npx vitest run 2>&1); code=$?
printf '%s\n' "$out" | grep -E 'Test Files|Tests ' | sed 's/^/     /'
expect_eq "vitest passes" 0 "$code"
expect_ok "vite build into internal/labui/dist" "cd web/lab && npm run build"
expect_eq "the build isn't committed (it's generated)" "internal/labui/dist/index.html" "$(git check-ignore internal/labui/dist/index.html)"
expect_ok "go build (embeds the console)" "go build -o bin/ ./cmd/..."

step "writ lab serves the console"
require_ports_free 8799
cp -R scenarios "$TMP/ws"
./bin/writ lab -dir "$TMP/ws" >"$TMP/lab.log" 2>&1 &
LAB_PID=$!
for _ in $(seq 1 40); do curl -s -o /dev/null "$LAB/api/v1/health" && break; sleep 0.25; done
expect_eq "no 'built without the console' warning" 0 "$(grep -c 'no web console' "$TMP/lab.log")"
show "curl -s $LAB/scenarios/sso-approval"
page=$(curl -s "$LAB/scenarios/sso-approval")
expect_contains "client-side routes get the app" '<div id="root"></div>' "$page"
asset=$(printf '%s' "$page" | grep -o '/assets/index-[^"]*\.js' | head -1)
hdrs=$(curl -sI "$LAB$asset")
expect_contains "its script is served" "200" "$(printf '%s' "$hdrs" | head -1)"
expect_contains "and cached for good (content-hashed name)" "immutable" "$hdrs"
csp=$(curl -sI "$LAB/" | grep -i '^content-security-policy')
note "$csp"
expect_contains "a strict Content-Security-Policy (no inline scripts)" "script-src 'self'" "$csp"
expect_contains "no framing" "frame-ancestors 'none'" "$csp"
expect_eq "the API still answers" true "$(curl -s "$LAB/api/v1/health" | jq -r .ok)"
kill "$LAB_PID" 2>/dev/null
LAB_PID=""

step "Playwright: a real browser against a real writ lab"
note "runs a saved scenario, builds and runs a new one, runs unsaved edits, edits a setup"
out=$(cd web/lab && npx playwright test --reporter=list 2>&1); code=$?
printf '%s\n' "$out" | grep -E '✓|✘|passed|failed' | sed 's/^/     /'
expect_eq "every browser test passes" 0 "$code"
expect_eq "none failed" 0 "$(printf '%s' "$out" | grep -c " failed")"

summary
