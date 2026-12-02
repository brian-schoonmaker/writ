#!/usr/bin/env bash
# Slice 16: the scenario engine. Setups and scenarios are versioned YAML
# files; `writ scenario run` builds a sandboxed gateway per setup and checks
# every step. The lab's API and web console (slices 17-19) run the same files.
# Human-readable version: docs/slices/16-scenario-engine.md
#
#   make validate SLICE=16
#
# No Docker needed: every sandbox runs in-process on loopback ports.
#
# Env: SKIP_GO_TEST=1 skips `go test` (CI runs it separately).

. "$(dirname "$0")/lib.sh"

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

printf '%sSlice 16 validation%s\n' "$B" "$RST"
require go jq

step "Unit tests pass (parsing, merging, runs, isolation, every repo scenario)"
if [ "${SKIP_GO_TEST:-0}" = 1 ]; then
	note "skipped (SKIP_GO_TEST=1)"
else
	expect_ok "go test -race ./internal/lab/..." "go test -race ./internal/lab/..."
fi
expect_ok "go build" "go build -o bin/ ./cmd/..."

step "writ scenario run: every scenario in scenarios/ passes"
out=$(run "./bin/writ scenario run scenarios/"); code=$?
printf '%s\n' "$out" | sed 's/^/     /'
expect_eq "exit code 0" 0 "$code"
expect_contains "all nine pass" "9 of 9 scenarios passed." "$out"
expect_eq "the repository's policy wasn't touched" "" "$(git status --porcelain -- policies/)"

step "Results as JSON (what the lab API will serve)"
json=$(./bin/writ scenario run -json scenarios/02-sso-approval.yaml)
show "writ scenario run -json scenarios/02-sso-approval.yaml | jq '.steps[] | {name, status, …}'"
printf '%s' "$json" | jq -c '.steps[] | {name, status, outcome: .call.outcome, refused: (.refused // [] | join("; "))}' | sed 's/^/     /'
expect_eq "the call waits for approval" "waiting approve" "$(printf '%s' "$json" | jq -r '.steps[0].call | "\(.outcome) \(.decision)"')"
expect_contains "mallory isn't an approver" "is not an approver" "$(printf '%s' "$json" | jq -r '.steps[1].refused[0]')"
expect_contains "alice can't approve her own agent's call" "two-person rule" "$(printf '%s' "$json" | jq -r '.steps[2].refused[0]')"
expect_eq "bob approves; the deploy runs" "ok bob@example.com" "$(printf '%s' "$json" | jq -r '.steps[3].call | "\(.outcome) \(.approver)"')"
expect_eq "with its sealed audit event (seq 1, approval recorded)" "1 bob@example.com" "$(printf '%s' "$json" | jq -r '.steps[3].call.event | "\(.seq) \(.approver)"')"
expect_eq "and the chain verifies" true "$(printf '%s' "$json" | jq -r '.steps[4].audit.ok')"

step "A wrong expectation fails the run, and says what differed"
cat >"$TMP/wrong.yaml" <<'EOF'
apiVersion: writ.dev/v1alpha1
kind: Scenario
name: wrong-expectation
setup: setups/render-dev.yaml
steps:
  - call: {agent: deploy-bot, tool: trigger_deploy, args: {serviceId: srv-sim-prod-api}}
    expect: {outcome: ok}
EOF
mkdir -p "$TMP/scn/setups" && cp scenarios/setups/*.yaml "$TMP/scn/setups/" && mv "$TMP/wrong.yaml" "$TMP/scn/"
out=$(./bin/writ scenario run "$TMP/scn/wrong.yaml" 2>&1); code=$?
printf '%s\n' "$out" | sed 's/^/     /'
expect_eq "exit code 1" 1 "$code"
expect_contains "names the check" 'FAIL outcome: want "ok", got "denied"' "$out"

step "Mistakes in files are caught before anything runs"
sed 's/expect:/expcet:/' "$TMP/scn/wrong.yaml" >"$TMP/scn/typo.yaml"
expect_contains "a typo'd field" 'unknown field "expcet"' "$(./bin/writ scenario run "$TMP/scn/typo.yaml" 2>&1)"
sed 's/setups\/render-dev.yaml/setups\/missing.yaml/' "$TMP/scn/wrong.yaml" >"$TMP/scn/nosetup.yaml"
expect_contains "a missing setup file" "setups/missing.yaml" "$(./bin/writ scenario run "$TMP/scn/nosetup.yaml" 2>&1)"

step "Same scenario, two setups: what a policy change actually changes"
cat >"$TMP/scn/prod-deploy.yaml" <<'EOF'
apiVersion: writ.dev/v1alpha1
kind: Scenario
name: prod-deploy
setup: setups/render-dev.yaml
steps:
  - call: {agent: deploy-bot, tool: trigger_deploy, args: {serviceId: srv-sim-prod-api}}
EOF
sed 's/render-dev.yaml/render-prod-approval.yaml/' "$TMP/scn/prod-deploy.yaml" >"$TMP/scn/prod-deploy-2.yaml"
a=$(./bin/writ scenario run -json "$TMP/scn/prod-deploy.yaml" | jq -r '.steps[0].call | "\(.decision)"')
b=$(./bin/writ scenario run -json "$TMP/scn/prod-deploy-2.yaml" 2>/dev/null | jq -r '.steps[0].call | "\(.decision)"')
note "render-dev: $a · render-prod-approval: $b"
expect_eq "render-dev denies the production deploy" deny "$a"
expect_eq "render-prod-approval asks a human instead" approve "$b"

summary
