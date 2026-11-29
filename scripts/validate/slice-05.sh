#!/usr/bin/env bash
# Slice 5: resource-aware policy (protected environments).
# Human-readable version: docs/slices/05-resource-policy.md
#
#   make validate SLICE=5
#
# Env: SKIP_GO_TEST=1 skips `go test` (CI runs it separately).
#      KEEP_RUNNING=1 leaves the Docker servers up at the end.
#
# Like slice 4, it edits policies/writ/data.json (to unprotect production for
# a moment) and restores it on exit; it refuses to run if policies/ is dirty.

. "$(dirname "$0")/lib.sh"
require go docker curl jq lsof git

DATA=policies/writ/data.json
RGW=http://localhost:8791/mcp
ADMIN=http://localhost:9791
TMP=$(mktemp -d)
cleanup() {
	[ -f "$TMP/data.json" ] && cp "$TMP/data.json" "$DATA"
	rm -rf "$TMP"
}
trap cleanup EXIT

printf '%sSlice 5 validation%s\n' "$B" "$RST"

if [ -n "$(git status --porcelain -- policies/)" ]; then
	printf '%spolicies/ has uncommitted changes; commit or stash them first:%s\n' "$RED" "$RST"
	git status --short -- policies/
	exit 2
fi
cp "$DATA" "$TMP/data.json"

decide() {
	curl -s "$RGW" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
		-H "Mcp-Session-Id: $SID" \
		-d '{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"'"$1"'","arguments":'"$2"'}}' |
		jq -r '.result | if .isError then .content[0].text else "ok" end'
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
expect_contains "protected-environment tests present" "test_destructive_in_protected_environment_denied" "$out"
case "$out" in *FAIL*) fail "no policy test fails" ;; *) pass "no policy test fails" ;; esac

step "The policy data marks production as protected"
out=$(run "jq -c '.upstreams.render | {environments, protected_environments}' $DATA")
printf '     %s\n' "$out"
expect_eq "production is protected" '["production"]' "$(jq -c .upstreams.render.protected_environments "$DATA")"

step "writ policy eval: the same deploy, two environments"
prod='[{"type":"service","id":"srv-1","name":"api","environmentId":"evm-sim-production","resolved":true}]'
stg='[{"type":"service","id":"srv-2","name":"api","environmentId":"evm-sim-staging","resolved":true}]'
out=$(run "./bin/writ policy eval -tool trigger_deploy -class destructive -resources '$prod'")
printf '     %s\n' "$(printf '%s' "$out" | jq -c .reasons)"
expect_eq "production deploy denied (negative case)" false "$(printf '%s' "$out" | jq .allow)"
out=$(run "./bin/writ policy eval -tool trigger_deploy -class destructive -resources '$stg'")
expect_eq "staging deploy allowed" true "$(printf '%s' "$out" | jq .allow)"

step "make start brings up the servers"
require_ports_free
out=$(run "make start")
expect_contains "Render gateway answered" "http://localhost:8791/healthz ok" "$out"

MCP_URL=$RGW
mcp_init >/dev/null 2>&1
BASE=$(curl -s "$ADMIN/audit/events?limit=1" | jq '.events[-1].id // 0')

step "Staging: destructive tools are allowed"
show "tools/call trigger_deploy, update_environment_variables on srv-sim-staging-api"
expect_eq "trigger_deploy on staging allowed" ok "$(decide trigger_deploy '{"serviceId":"srv-sim-staging-api"}')"
expect_eq "update_environment_variables on staging allowed" ok \
	"$(decide update_environment_variables '{"serviceId":"srv-sim-staging-api","envVars":[{"key":"A","value":"b"}]}')"

step "Production: destructive tools are denied, naming the service and environment (negative case)"
show "tools/call trigger_deploy on srv-sim-prod-api"
out=$(decide trigger_deploy '{"serviceId":"srv-sim-prod-api"}')
printf '     %s\n' "$out"
expect_eq "trigger_deploy on production denied" \
	'writ: denied by policy: service srv-sim-prod-api (api-production) is in protected environment "production"; trigger_deploy is destructive' "$out"
expect_contains "update_environment_variables on the production worker denied" 'protected environment \"production\"' \
	"$(decide update_environment_variables '{"serviceId":"srv-sim-prod-worker","envVars":[{"key":"A","value":"b"}]}' | jq -R .)"

step "Production: reads still work"
expect_eq "list_deploys on production allowed" ok "$(decide list_deploys '{"serviceId":"srv-sim-prod-api"}')"
expect_eq "get_service on production allowed" ok "$(decide get_service '{"serviceId":"srv-sim-prod-api"}')"

step "The denied deploy never reached Render"
deps=$(curl -s "$RGW" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' -H "Mcp-Session-Id: $SID" \
	-d '{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"list_deploys","arguments":{"serviceId":"srv-sim-prod-api"}}}' |
	jq -r '.result.content[0].text | fromjson | length')
printf '     production deploys: %s\n' "$deps"
expect_eq "only the seeded deploy exists" 1 "$deps"

step "Unknown targets are denied for changes (fail closed, negative case)"
out=$(decide trigger_deploy '{"serviceId":"srv-does-not-exist"}')
printf '     %s\n' "$out"
expect_contains "denied because the environment is unknown" "could not determine the environment of service srv-does-not-exist" "$out"

step "The audit log records which resources each decision considered"
events=$(run "curl -s '$ADMIN/audit/events?after=$BASE&tool=trigger_deploy'")
printf '%s' "$events" | jq -r '.events[] | "\(.outcome) \([.resources[]? | "\(.id)@\(.environmentId // "?")"] | join(","))"' | sed 's/^/     /'
expect_eq "deploys: staging ok, production denied, unknown denied" \
	"ok:srv-sim-staging-api@evm-sim-staging denied:srv-sim-prod-api@evm-sim-production denied:srv-does-not-exist@?" \
	"$(printf '%s' "$events" | jq -r '[.events[] | "\(.outcome):\([.resources[]? | "\(.id)@\(.environmentId // "?")"] | join(","))"] | join(" ")')"

step "Unprotect production in the policy data: the deploy is allowed (no restart)"
show "jq '.upstreams.render.protected_environments = []' $DATA"
jq '.upstreams.render.protected_environments = []' "$TMP/data.json" >"$DATA"
out=denied
for _ in $(seq 1 40); do
	out=$(decide trigger_deploy '{"serviceId":"srv-sim-prod-api"}')
	[ "$out" = ok ] && break
	sleep 0.25
done
expect_eq "trigger_deploy on production allowed after the change" ok "$out"

step "Restore the policy: production is protected again"
cp "$TMP/data.json" "$DATA"
out=ok
for _ in $(seq 1 40); do
	out=$(decide trigger_deploy '{"serviceId":"srv-sim-prod-api"}')
	[ "$out" != ok ] && break
	sleep 0.25
done
expect_contains "denied again" 'protected environment' "$out"
expect_eq "policies/ back to its committed state" "" "$(git status --porcelain -- policies/)"

if [ "${KEEP_RUNNING:-0}" = 1 ]; then
	step "Leave the servers running"
	note "KEEP_RUNNING=1; stop them with: make stop"
else
	step "make stop removes the servers"
	run "make stop" >/dev/null
	expect_eq "Render gateway is down (000)" 000 "$(curl -s -o /dev/null -w '%{http_code}' http://localhost:8791/healthz)"
fi

summary
