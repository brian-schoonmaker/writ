#!/usr/bin/env bash
# Slice 2: Render adapter + offline Render simulator.
# Human-readable version: docs/slices/02-render-adapter.md
#
#   make validate SLICE=2
#
# Env: SKIP_GO_TEST=1   skips `go test` (CI runs it separately).
#      KEEP_RUNNING=1   leaves the Docker servers up at the end.
#      CHECK_CATALOG=1  re-generates the catalog from GitHub and checks it is
#                       unchanged (needs gh; ~60 API calls).
#      RENDER_API_KEY   if set to a real key, also checks against mcp.render.com
#                       using read-only calls.

. "$(dirname "$0")/lib.sh"
require go docker curl jq lsof

REAL_KEY=${RENDER_API_KEY:-}
unset RENDER_API_KEY # keep the real key away from everything but step "real Render"

RGW=http://localhost:8791/mcp
RSIM=http://localhost:8091/mcp
SIM_KEY=rnd_sim_demo_key_not_a_secret
INIT='{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"'"$MCP_PROTOCOL"'","capabilities":{},"clientInfo":{"name":"validate","version":"0"}}}'

printf '%sSlice 2 validation%s\n' "$B" "$RST"

step "Unit tests pass"
if [ "${SKIP_GO_TEST:-0}" = 1 ]; then
	note "skipped (SKIP_GO_TEST=1)"
else
	expect_ok "go test -race ./..." "go test -race ./..."
fi

step "Binaries build"
expect_ok "go build" "go build -o bin/ ./cmd/..."

step "The Render tool catalog is embedded and pinned"
summary_line=$(run "jq -r '\"\\(.source)@\\(.commit): \\(.tools | length) tools\"' internal/render/catalog.json")
printf '     %s\n' "$summary_line"
pinned=$(sed -n 's/^RENDER_MCP_COMMIT := //p' Makefile)
expect_contains "catalog commit matches RENDER_MCP_COMMIT ($pinned)" "@$pinned:" "$summary_line"
CATALOG_TOOLS=$(jq -r '.tools[].name' internal/render/catalog.json | sort)
expect_eq "53 tools" 53 "$(printf '%s\n' "$CATALOG_TOOLS" | grep -c .)"
expect_eq "trigger_deploy is marked destructive by Render" true \
	"$(jq '.tools[] | select(.name=="trigger_deploy") | .annotations.destructiveHint' internal/render/catalog.json)"

if [ "${CHECK_CATALOG:-0}" = 1 ]; then
	step "Regenerating the catalog from GitHub reproduces it exactly"
	require gh
	run "make render-catalog" | tail -n 2 | sed 's/^/     /'
	expect_ok "catalog unchanged" "git diff --exit-code --stat -- internal/render/catalog.json"
fi

step "writ refuses to start the Render adapter without a key (negative case)"
show "./bin/writ serve -upstream-preset render"
out=$(./bin/writ serve -upstream-preset render 2>&1)
code=$?
printf '     %s\n' "$out"
expect_eq "exit code is 1" 1 "$code"
expect_contains "names the missing variable" "RENDER_API_KEY is not set" "$out"

step "make start brings up all four servers"
require_ports_free
out=$(run "make start")
printf '%s\n' "$out" | grep waiting | sed 's/^/     /'
expect_contains "simulator answered" "$RSIM ok" "$out"
expect_contains "Render gateway answered" "http://localhost:8791/healthz ok" "$out"
status=$(run "docker ps --filter name=writ- --format '{{.Names}} {{.State}}' | sort")
printf '%s\n' "$status" | sed 's/^/     /'
expect_contains "writ-rendersim-1 is running" "writ-rendersim-1 running" "$status"
expect_contains "writ-gateway-render-1 is running" "writ-gateway-render-1 running" "$status"

step "The simulator rejects requests without the key (negative case)"
show "curl -s -o /dev/null -w '%{http_code}' $RSIM $MCP_HEADERS -d '$INIT'"
code=$(eval "curl -s -o /dev/null -w '%{http_code}' $RSIM $MCP_HEADERS -d '$INIT'")
printf '     %s\n' "$code"
expect_eq "HTTP 401 without a key" 401 "$code"
show "curl -s -o /dev/null -w '%{http_code}' $RSIM $MCP_HEADERS -H 'Authorization: Bearer wrong' -d '$INIT'"
code=$(eval "curl -s -o /dev/null -w '%{http_code}' $RSIM $MCP_HEADERS -H 'Authorization: Bearer wrong' -d '$INIT'")
printf '     %s\n' "$code"
expect_eq "HTTP 401 with a wrong key" 401 "$code"

step "curl: open a session with the Render gateway, sending no key"
MCP_URL=$RGW
mcp_init
expect_eq "initialize returned a session ID" yes "$([ -n "$SID" ] && echo yes || echo no)"
expect_eq "initialized notification accepted" 202 "$INIT_CODE"
expect_eq "serverInfo.name is writ" writ "$(printf '%s' "$INIT_RESP" | jq -r .result.serverInfo.name)"

step "The gateway serves Render's full catalog, hints included"
mcp_rpc 2 tools/list '{}'
gw_tools=$(printf '%s' "$RESP" | jq -r '.result.tools[].name' | sort)
expect_eq "same 53 tool names as the catalog" "$CATALOG_TOOLS" "$gw_tools"
expect_eq "trigger_deploy still marked destructive" true \
	"$(printf '%s' "$RESP" | jq '.result.tools[] | select(.name=="trigger_deploy") | .annotations.destructiveHint')"

step "Read: list_services returns the simulated services"
mcp_tool list_services '{}'
services=$(printf '%s' "$RESP" | jq -r '.result.content[0].text | fromjson | .[] | "\(.id) \(.environmentId)"')
printf '%s\n' "$services" | sed 's/^/     /'
expect_contains "staging API" "srv-sim-staging-api evm-sim-staging" "$services"
expect_contains "production API" "srv-sim-prod-api evm-sim-production" "$services"

step "Write: trigger_deploy creates a deploy that list_deploys then shows"
mcp_tool trigger_deploy '{"serviceId":"srv-sim-staging-api"}'
dep=$(printf '%s' "$RESP" | jq -r '.result.content[0].text | fromjson | .id')
expect_eq "deploy created" created "$(printf '%s' "$RESP" | jq -r '.result.content[0].text | fromjson | .status')"
mcp_tool list_deploys '{"serviceId":"srv-sim-staging-api"}'
expect_eq "newest deploy is the one just triggered" "$dep" "$(printf '%s' "$RESP" | jq -r '.result.content[0].text | fromjson | .[0].id')"

step "Secret values are not echoed back to the agent"
mcp_tool update_environment_variables '{"serviceId":"srv-sim-staging-api","envVars":[{"key":"API_TOKEN","value":"hunter2"}]}'
expect_contains "the key name is returned" "API_TOKEN" "$RESP"
case "$RESP" in *hunter2*) fail "the value is not returned" "response contains hunter2" ;; *) pass "the value is not returned" ;; esac

step "Errors look like Render's (negative cases)"
mcp_tool trigger_deploy '{}'
expect_contains "missing required parameter" 'required parameter \"serviceId\" is missing' "$RESP"
mcp_tool get_metrics '{"resourceId":"srv-sim-prod-api","metricTypes":["cpu_usage"]}'
expect_contains "unsimulated tools say so" "get_metrics is not simulated" "$RESP"

step "The key never appears in the gateway's logs"
show "docker compose logs gateway-render | grep -c $SIM_KEY"
count=$(docker compose logs gateway-render 2>&1 | grep -c "$SIM_KEY")
printf '     %s\n' "$count"
expect_eq "zero occurrences" 0 "$count"

step "Generic and Render gateways are the same binary with different flags"
images=$(run "docker inspect -f '{{.Image}}' writ-gateway-1 writ-gateway-render-1 | sort -u | wc -l | tr -d ' '")
printf '     distinct images: %s\n' "$images"
expect_eq "one image for both" 1 "$images"
cmds=$(run "docker inspect -f '{{.Name}} {{join .Config.Cmd \" \"}}' writ-gateway-1 writ-gateway-render-1")
printf '%s\n' "$cmds" | sed 's/^/     /'
expect_contains "Render gateway uses the render preset" "-upstream-preset=render" "$cmds"

step "A wrong key makes the gateway fail fast, not retry (negative case)"
show "RENDER_API_KEY=wrong ./bin/writ serve -upstream-preset render -upstream-url $RSIM -listen :8799 -ready-timeout 30s"
start=$(date +%s)
out=$(RENDER_API_KEY=wrong ./bin/writ serve -upstream-preset render -upstream-url "$RSIM" -listen :8799 -ready-timeout 30s 2>&1 | tail -n 1)
elapsed=$(($(date +%s) - start))
printf '     %s\n     (%ss)\n' "$(printf '%s' "$out" | cut -c1-160)" "$elapsed"
expect_contains "says the credentials were rejected" "rejected the gateway's credentials (HTTP 401)" "$out"
expect_eq "exited within 5s instead of retrying for 30s" yes "$([ "$elapsed" -le 5 ] && echo yes || echo no)"

step "Real Render (optional, read-only)"
if [ -z "$REAL_KEY" ]; then
	note "skipped: set RENDER_API_KEY to a real key to check against $(printf 'https://mcp.render.com/mcp')"
else
	show "RENDER_API_KEY=*** ./bin/writ serve -upstream-preset render -listen :8792 &"
	RENDER_API_KEY=$REAL_KEY ./bin/writ serve -upstream-preset render -listen :8792 >"${TMPDIR:-/tmp}/writ-real.log" 2>&1 &
	real_pid=$!
	for _ in $(seq 1 40); do curl -s -o /dev/null http://localhost:8792/healthz && break; sleep 0.25; done
	live=$(run "./bin/mcpprobe -url http://localhost:8792/mcp tools" | tail -n +2 | awk '{print $1}' | sort)
	expect_eq "real Render tools listed through Writ" yes "$([ -n "$live" ] && echo yes || echo no)"
	added=$(comm -13 <(printf '%s\n' "$CATALOG_TOOLS") <(printf '%s\n' "$live") | tr '\n' ' ')
	removed=$(comm -23 <(printf '%s\n' "$CATALOG_TOOLS") <(printf '%s\n' "$live") | tr '\n' ' ')
	if [ -z "$added$removed" ]; then pass "live tool list matches the catalog"; else note "catalog drift: new [${added% }] gone [${removed% }]; run make render-catalog RENDER_MCP_COMMIT=main"; fi
	out=$(run "./bin/mcpprobe -url http://localhost:8792/mcp call list_workspaces")
	expect_eq "read-only list_workspaces succeeds" yes "$(printf '%s' "$out" | jq -e 'type == "array"' >/dev/null 2>&1 && echo yes || echo no)"
	kill "$real_pid" 2>/dev/null
	wait "$real_pid" 2>/dev/null
	if grep -q "$REAL_KEY" "${TMPDIR:-/tmp}/writ-real.log"; then fail "real key absent from gateway logs"; else pass "real key absent from gateway logs"; fi
	rm -f "${TMPDIR:-/tmp}/writ-real.log"
fi

if [ "${KEEP_RUNNING:-0}" = 1 ]; then
	step "Leave the servers running"
	note "KEEP_RUNNING=1; stop them with: make stop"
else
	step "make stop removes all four servers"
	run "make stop" >/dev/null
	for port in 8090 8790 8091 8791; do
		code=$(curl -s -o /dev/null -w '%{http_code}' "http://localhost:$port/")
		expect_eq "nothing listening on :$port (000)" 000 "$code"
	done
fi

summary
