#!/usr/bin/env bash
# Slice 4: tool classes and policy enforcement with OPA.
# Human-readable version: docs/slices/04-policy.md
#
#   make validate SLICE=4
#
# Env: SKIP_GO_TEST=1 skips `go test` (CI runs it separately).
#      KEEP_RUNNING=1 leaves the Docker servers up at the end.
#
# The script switches the Render gateway to read-only by editing
# policies/writ/data.json, exactly as an operator would, and restores the file
# on exit. It refuses to run if that file has uncommitted changes.

. "$(dirname "$0")/lib.sh"
require go docker curl jq lsof git

DATA=policies/writ/data.json
GW=http://localhost:8790/mcp
RGW=http://localhost:8791/mcp
ADMIN=http://localhost:9791
TMP=$(mktemp -d)
cleanup() {
	[ -f "$TMP/data.json" ] && cp "$TMP/data.json" "$DATA"
	rm -f policies/writ/broken.rego
	rm -rf "$TMP"
}
trap cleanup EXIT

printf '%sSlice 4 validation%s\n' "$B" "$RST"

if [ -n "$(git status --porcelain -- policies/)" ]; then
	printf '%spolicies/ has uncommitted changes; commit or stash them first:%s\n' "$RED" "$RST"
	git status --short -- policies/
	exit 2
fi
cp "$DATA" "$TMP/data.json"

# decide URL SESSION TOOL ARGS: print "ok" or the tool error text.
decide() {
	curl -s "$1" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
		-H "Mcp-Session-Id: $2" \
		-d '{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"'"$3"'","arguments":'"$4"'}}' |
		jq -r '.result | if .isError then .content[0].text else "ok" end'
}

step "Unit tests pass (Go and Rego)"
if [ "${SKIP_GO_TEST:-0}" = 1 ]; then
	note "skipped (SKIP_GO_TEST=1)"
else
	expect_ok "go test -race ./..." "go test -race ./..."
fi

step "Binaries build"
expect_ok "go build" "go build -o bin/ ./cmd/..."

step "writ policy test runs the Rego unit tests"
out=$(run "./bin/writ policy test")
printf '%s\n' "$out" | tail -n 1 | sed 's/^/     /'
total=$(printf '%s\n' "$out" | sed -n 's|^\([0-9]*\)/\([0-9]*\) policy tests passed$|\1 \2|p')
expect_eq "all policy tests pass" yes "$(set -- $total; [ -n "${1:-}" ] && [ "$1" = "$2" ] && echo yes || echo no)"

step "writ policy eval answers what-if questions"
out=$(run "./bin/writ policy eval -upstream render -tool trigger_deploy -class destructive")
expect_eq "destructive tool allowed in readwrite mode" true "$(printf '%s' "$out" | jq .allow)"
out=$(run "./bin/writ policy eval -upstream fake -tool reset_store -class unknown")
printf '     %s\n' "$(printf '%s' "$out" | jq -c .reasons)"
expect_eq "unclassified tool denied (negative case)" false "$(printf '%s' "$out" | jq .allow)"

step "writ policy build produces a versioned bundle"
out=$(run "./bin/writ policy build -out $TMP/bundle.tar.gz")
printf '     %s\n' "$out"
expect_contains "bundle written with a revision" "revision" "$out"

step "A broken policy is rejected at build time (negative case)"
cp -R policies "$TMP/broken-policies"
printf 'package writ.authz\n\nnope := undefined_function(1)\n' >"$TMP/broken-policies/writ/broken.rego"
show "./bin/writ policy build -dir <copy with a broken rule>"
out=$(./bin/writ policy build -dir "$TMP/broken-policies" -out "$TMP/x.tar.gz" 2>&1)
printf '     %s\n' "$(printf '%s' "$out" | head -n 2 | tr '\n' ' ' | cut -c1-150)"
expect_contains "compile error reported" "compile policies" "$out"

step "The production OPA config: credentials required, format valid"
show "./bin/writ serve -upstream-cmd ./bin/fakemcp -policy-config deploy/opa/production.example.yaml"
out=$(env -u WRIT_BUNDLE_TOKEN -u WRIT_DECISION_LOG_TOKEN ./bin/writ serve -upstream-cmd ./bin/fakemcp -policy-config deploy/opa/production.example.yaml 2>&1 | tail -n 1)
printf '     %s\n' "$out"
expect_contains "names the missing variables" "environment variables not set: WRIT_BUNDLE_TOKEN, WRIT_DECISION_LOG_TOKEN" "$out"
show "WRIT_BUNDLE_TOKEN=x WRIT_DECISION_LOG_TOKEN=y ./bin/writ serve ... -policy-config deploy/opa/production.example.yaml -ready-timeout 3s"
out=$(WRIT_BUNDLE_TOKEN=x WRIT_DECISION_LOG_TOKEN=y ./bin/writ serve -upstream-cmd ./bin/fakemcp -policy-config deploy/opa/production.example.yaml -ready-timeout 3s 2>&1 | tail -n 1)
printf '     %s\n' "$out"
expect_contains "production example is valid OPA config (it only fails to reach the example host)" "waiting for policy bundle" "$out"

step "No policy bundle, no gateway (negative case)"
printf 'services:\n  policy:\n    url: http://127.0.0.1:9\nbundles:\n  writ:\n    service: policy\n    resource: bundle.tar.gz\n' >"$TMP/unreachable.yaml"
show "./bin/writ serve -upstream-cmd ./bin/fakemcp -policy-config <unreachable bundle service> -ready-timeout 3s"
out=$(./bin/writ serve -upstream-cmd ./bin/fakemcp -policy-config "$TMP/unreachable.yaml" -ready-timeout 3s 2>&1 | tail -n 1)
printf '     %s\n' "$out"
expect_contains "refuses to serve without a policy" "waiting for policy bundle" "$out"

step "make start brings up the bundle server and policy-enforcing gateways"
require_ports_free
out=$(run "make start")
expect_contains "bundle server answered" "http://localhost:8181/status ok" "$out"
expect_contains "Render gateway answered" "http://localhost:8791/healthz ok" "$out"
out=$(run "curl -s http://localhost:8181/status")
printf '%s\n' "$out" | sed 's/^/     /'
expect_contains "bundle server reports a revision" "revision:" "$out"
logs=$(docker compose logs gateway-render 2>&1)
expect_contains "Render gateway enabled policy" "policy enabled" "$logs"

MCP_URL=$GW
mcp_init >/dev/null 2>&1
GSID=$SID
MCP_URL=$RGW
mcp_init >/dev/null 2>&1
RSID=$SID
BASE=$(curl -s "$ADMIN/audit/events?limit=1" | jq '.events[-1].id // 0')

step "Out of the box: unclassified tools are denied, and never reach the upstream"
show "tools/call create_item, reset_store, list_items via $GW"
expect_eq "create_item (write) allowed" ok "$(decide "$GW" "$GSID" create_item '{"name":"policy-check"}')"
out=$(decide "$GW" "$GSID" reset_store '{}')
printf '     %s\n' "$out"
expect_eq "reset_store (no annotations) denied" "writ: denied by policy: reset_store is unclassified; Writ denies tools it can't classify" "$out"
items=$(curl -s "$GW" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' -H "Mcp-Session-Id: $GSID" \
	-d '{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"list_items","arguments":{}}}' | jq -c '[.result.structuredContent.items[].name]')
expect_contains "the store was not reset" '"policy-check"' "$items"

step "Render gateway in readwrite mode allows a deploy"
expect_eq "trigger_deploy allowed" ok "$(decide "$RGW" "$RSID" trigger_deploy '{"serviceId":"srv-sim-staging-api"}')"
REV1=$(curl -s "$ADMIN/audit/events?limit=1" | jq -r '.events[0].policyRevision')
printf '     policy revision: %s\n' "$REV1"

step "Switch Render to read-only by editing the policy data (no restart)"
show "sed -i 's/\"render\": { \"mode\": \"readwrite\" }/\"render\": { \"mode\": \"readonly\" }/' $DATA"
jq '.upstreams.render.mode = "readonly"' "$TMP/data.json" >"$DATA"
start=$(date +%s)
out=ok
for _ in $(seq 1 40); do
	out=$(decide "$RGW" "$RSID" trigger_deploy '{"serviceId":"srv-sim-staging-api"}')
	[ "$out" != ok ] && break
	sleep 0.25
done
printf '     after %ss: %s\n' "$(($(date +%s) - start))" "$out"
expect_eq "trigger_deploy now denied with a reason" \
	'writ: denied by policy: upstream "render" is read-only; trigger_deploy is a destructive tool' "$out"
expect_contains "update_environment_variables denied" "read-only" \
	"$(decide "$RGW" "$RSID" update_environment_variables '{"serviceId":"srv-sim-staging-api","envVars":[{"key":"A","value":"b"}]}')"
expect_eq "list_services (read) still allowed" ok "$(decide "$RGW" "$RSID" list_services '{}')"
expect_eq "list_workspaces allowed (Render profile corrects its hint)" ok "$(decide "$RGW" "$RSID" list_workspaces '{}')"
expect_eq "generic gateway unaffected (create_item allowed)" ok "$(decide "$GW" "$GSID" create_item '{"name":"still-rw"}')"

step "The audit log records denials with class, decision, and policy revision"
events=$(run "curl -s '$ADMIN/audit/events?after=$BASE&outcome=denied'")
printf '%s' "$events" | jq -r '.events[] | "\(.tool) \(.class) \(.decisionId[0:8])… rev \(.policyRevision)"' | sed 's/^/     /'
denied=$(printf '%s' "$events" | jq '.events[0]')
expect_eq "denied deploy recorded" "trigger_deploy destructive denied" "$(printf '%s' "$denied" | jq -r '"\(.tool) \(.class) \(.outcome)"')"
expect_eq "decision ID recorded" yes "$([ -n "$(printf '%s' "$denied" | jq -r '.decisionId // empty')" ] && echo yes || echo no)"
REV2=$(printf '%s' "$denied" | jq -r .policyRevision)
expect_eq "a new policy revision made the decision" yes "$([ -n "$REV2" ] && [ "$REV2" != "$REV1" ] && echo yes || echo no)"

step "A broken policy edit keeps the last good policy in force (negative case)"
printf 'package writ.authz\n\noops := \n' >policies/writ/broken.rego
sleep 3
out=$(run "curl -s -w ' [%{http_code}]' http://localhost:8181/status")
printf '     %s\n' "$(printf '%s' "$out" | head -n 1)"
expect_contains "bundle server reports the error" "[422]" "$out"
expect_contains "read-only still enforced" "read-only" "$(decide "$RGW" "$RSID" trigger_deploy '{"serviceId":"srv-sim-staging-api"}')"

step "Restore the policy: deploys are allowed again"
rm -f policies/writ/broken.rego
cp "$TMP/data.json" "$DATA"
out=denied
for _ in $(seq 1 40); do
	out=$(decide "$RGW" "$RSID" trigger_deploy '{"serviceId":"srv-sim-staging-api"}')
	[ "$out" = ok ] && break
	sleep 0.25
done
expect_eq "trigger_deploy allowed after restore" ok "$out"
expect_eq "policies/ back to its committed state" "" "$(git status --porcelain -- policies/)"

if [ "${KEEP_RUNNING:-0}" = 1 ]; then
	step "Leave the servers running"
	note "KEEP_RUNNING=1; stop them with: make stop"
else
	step "make stop removes the servers"
	run "make stop" >/dev/null
	code=$(curl -s -o /dev/null -w '%{http_code}' http://localhost:8181/status)
	expect_eq "bundle server is down (000)" 000 "$code"
fi

summary
