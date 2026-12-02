#!/usr/bin/env bash
# Slice 17: the lab API. `writ lab` serves /api/v1 (OpenAPI-described) over a
# workspace of setup and scenario files: create, validate, run in sandboxed
# gateways, follow runs live (server-sent events), and see each call's trace.
# Human-readable version: docs/slices/17-lab-api.md
#
#   make validate SLICE=17
#
# No Docker needed. Serves a copy of scenarios/ on 127.0.0.1:8799.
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

printf '%sSlice 17 validation%s\n' "$B" "$RST"
require go curl jq

J=(-H 'Content-Type: application/json')
# events RUN_ID: the run's server-sent event names, one per line.
events() { curl -sN --max-time 60 "$API/runs/$1/events" | sed -n 's/^event: //p'; }
# runjson BODY: start a run, wait for it, print the run.
runjson() {
	local id
	id=$(curl -s -X POST "$API/runs" "${J[@]}" -d "$1" | jq -r .id)
	events "$id" >/dev/null
	curl -s "$API/runs/$id"
}

step "Unit tests pass (API, guard, workspace files, runs, traces, OpenAPI coverage)"
if [ "${SKIP_GO_TEST:-0}" = 1 ]; then
	note "skipped (SKIP_GO_TEST=1)"
else
	expect_ok "go test -race ./internal/labapi/... ./internal/lab/..." "go test -race ./internal/labapi/... ./internal/lab/..."
fi
expect_ok "go build" "go build -o bin/ ./cmd/..."

step "writ lab serves loopback only"
out=$(./bin/writ lab -listen 0.0.0.0:8799 2>&1); code=$?
expect_eq "refuses a public address (exit 1)" 1 "$code"
expect_contains "and says why" "beyond loopback it needs sign-in" "$out"
require_ports_free 8799
cp -R scenarios "$TMP/ws"
show "writ lab -dir $TMP/ws   # a copy of scenarios/"
./bin/writ lab -dir "$TMP/ws" >"$TMP/lab.log" 2>&1 &
LAB_PID=$!
for _ in $(seq 1 40); do curl -s -o /dev/null "$API/health" && break; sleep 0.25; done
expect_eq "health" true "$(curl -s "$API/health" | jq -r .ok)"
expect_contains "OpenAPI document" "openapi: 3.1.0" "$(curl -s "$API/openapi.yaml" | head -1)"

step "It refuses requests a hostile web page could make"
expect_eq "another Host (DNS rebinding): 403" 403 "$(curl -s -o /dev/null -w '%{http_code}' -H 'Host: evil.example' "$API/health")"
expect_eq "a form post: 415" 415 "$(curl -s -o /dev/null -w '%{http_code}' -X PUT -d x=1 "$API/setups/x")"
expect_eq "JSON from another origin: 403" 403 "$(curl -s -o /dev/null -w '%{http_code}' -X PUT "${J[@]}" -H 'Origin: https://evil.example' -d '{}' "$API/setups/x")"

step "Setups and scenarios: the files in the workspace"
show "curl -s $API/scenarios | jq '.items[] | {name: .scenario.name, setupName, file}'"
curl -s "$API/scenarios" | jq -c '.items[] | {name: .scenario.name, setupName, file}' | sed 's/^/     /'
expect_eq "9 scenarios" 9 "$(curl -s "$API/scenarios" | jq '.items | length')"
expect_eq "6 setups" 6 "$(curl -s "$API/setups" | jq '.items | length')"
expect_eq "Render's tools, classified (trigger_deploy)" destructive "$(curl -s "$API/upstreams/render-sim/tools" | jq -r '.tools[] | select(.name == "trigger_deploy") | .class')"

SETUP='{"apiVersion":"writ.dev/v1alpha1","kind":"Setup","name":"render-unprotected","description":"Production not protected.",
 "upstream":{"kind":"render-sim"},"policy":{"data":{"upstreams":{"render":{"protected_environments":[]}}}},
 "agents":[{"name":"deploy-bot","onBehalfOf":"alice","scopes":["render:destructive"]}]}'
show "curl -X PUT $API/setups/render-unprotected -H 'Content-Type: application/json' -d '{…protected_environments: []…}'"
expect_eq "create a setup (201)" 201 "$(curl -s -o /dev/null -w '%{http_code}' -X PUT "${J[@]}" -d "$SETUP" "$API/setups/render-unprotected")"
expect_contains "written as a readable file" $'apiVersion: writ.dev/v1alpha1\nkind: Setup\nname: render-unprotected' "$(cat "$TMP/ws/setups/render-unprotected.yaml")"
bad=$(curl -s -X PUT "${J[@]}" -d "${SETUP/render-sim/render-real}" "$API/setups/render-unprotected")
expect_contains "an invalid setup is refused, naming the problem" 'upstream.kind \"render-real\"' "$bad"
expect_contains "a setup in use can't be deleted" "used by" "$(curl -s -X DELETE "$API/setups/render-dev")"

SC='{"apiVersion":"writ.dev/v1alpha1","kind":"Scenario","name":"prod-deploy","setup":"render-unprotected",
 "steps":[{"call":{"agent":"deploy-bot","tool":"trigger_deploy","args":{"serviceId":"srv-sim-prod-api"}}}]}'
expect_eq "create a scenario, its setup given by name (201)" 201 "$(curl -s -o /dev/null -w '%{http_code}' -X PUT "${J[@]}" -d "$SC" "$API/scenarios/prod-deploy")"
expect_contains "stored with the setup's file" "setup: setups/render-unprotected.yaml" "$(cat "$TMP/ws/prod-deploy.yaml")"
v=$(curl -s -X POST "$API/validate" "${J[@]}" -d '{"yaml":"apiVersion: writ.dev/v1alpha1\nkind: Scenario\nname: x\nsetup: render-dev\nsteps:\n  - {call: {tool: a}, wait: 1s}\n"}')
expect_eq "validate (for editors): not ok" false "$(printf '%s' "$v" | jq -r .ok)"
expect_contains "with the problem" "exactly one of call, approve" "$(printf '%s' "$v" | jq -r '.problems[0]')"

step "Run a scenario and follow it live"
show "curl -X POST $API/runs -d '{\"scenario\":\"sso-approval\"}'; curl -N $API/runs/<id>/events"
id=$(curl -s -X POST "$API/runs" "${J[@]}" -d '{"scenario":"sso-approval"}' | jq -r .id)
ev=$(events "$id" | xargs)
note "events: $ev"
expect_eq "five steps stream, then done" "step step step step step done" "$ev"
run=$(curl -s "$API/runs/$id")
printf '%s' "$run" | jq -c '.steps[] | {name, status, outcome: .call.outcome, refused: (.refused // [])[0]}' | sed 's/^/     /'
expect_eq "the run passed" true "$(printf '%s' "$run" | jq -r .result.passed)"
spans=$(printf '%s' "$run" | jq -r '.steps[3].call.spans[] | "\(.name) \(.durationMs)ms"')
printf '%s\n' "$spans" | sed 's/^/     /'
expect_contains "the approved call's trace shows the wait for bob" "writ.approval" "$spans"
expect_contains "and the upstream call" "upstream tools/call trigger_deploy" "$spans"
tid=$(printf '%s' "$run" | jq -r '.steps[3].call.event.traceId')
expect_eq "the trace is linked from the audit event" 200 "$(curl -s -o /dev/null -w '%{http_code}' "$API/traces/$tid")"
expect_eq "the API agrees with the CLI" "$(./bin/writ scenario run -json scenarios/02-sso-approval.yaml | jq -c '[.steps[].status]')" "$(printf '%s' "$run" | jq -c '[.result.steps[].status]')"

step "One scenario, three setups (what the compare view will show)"
for s in render-dev render-unprotected render-prod-approval; do
	d=$(runjson "{\"scenario\":\"prod-deploy\",\"setup\":\"$s\"}" | jq -r '.result.steps[0].call.decision')
	note "$s: $d"
	eval "dec_${s//-/_}=$d"
done
expect_eq "render-dev denies the production deploy" deny "$dec_render_dev"
expect_eq "render-unprotected allows it" allow "$dec_render_unprotected"
expect_eq "render-prod-approval asks a human" approve "$dec_render_prod_approval"
expect_eq "recent runs are listed" 4 "$(curl -s "$API/runs" | jq '.runs | length')"

summary
