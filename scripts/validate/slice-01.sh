#!/usr/bin/env bash
# Slice 1: the gateway as a transparent pass-through proxy (generic adapter).
# Human-readable version: docs/slices/01-pass-through-proxy.md
#
#   make validate SLICE=1
#
# Env: SKIP_GO_TEST=1 skips `go test` (CI runs it separately).
#      KEEP_RUNNING=1 leaves the Docker servers up at the end.

. "$(dirname "$0")/lib.sh"
require go docker curl jq lsof

GATEWAY=http://localhost:8790/mcp
UPSTREAM=http://localhost:8090/mcp

printf '%sSlice 1 validation%s\n' "$B" "$RST"

step "Unit tests pass"
if [ "${SKIP_GO_TEST:-0}" = 1 ]; then
	note "skipped (SKIP_GO_TEST=1)"
else
	expect_ok "go test -race ./..." "go test -race ./..."
fi

step "The writ binary builds"
expect_ok "go build" "go build -o bin/ ./cmd/..."
out=$(run "./bin/writ version")
printf '     %s\n' "$out"
expect_contains "writ version prints a version" "writ 0." "$out"

step "writ serve refuses to start without an upstream (negative case)"
show "./bin/writ serve"
out=$(./bin/writ serve 2>&1)
code=$?
printf '     %s\n' "$out"
expect_eq "exit code is 1" 1 "$code"
expect_contains "says an upstream is required" "one of -upstream-url, -upstream-cmd, or -upstream-preset is required" "$out"

step "Over stdio, the gateway shows the upstream's tools"
gw_tools=$(run "./bin/mcpprobe -cmd './bin/writ serve -upstream-cmd ./bin/fakemcp' tools 2>/dev/null")
printf '%s\n' "$gw_tools" | sed 's/^/     /'
up_tools=$(./bin/mcpprobe -cmd ./bin/fakemcp tools 2>/dev/null)
expect_eq "same table as calling fakemcp directly" "$up_tools" "$gw_tools"

step "Over stdio, a call round-trips through the gateway"
out=$(run "./bin/mcpprobe -cmd './bin/writ serve -upstream-cmd ./bin/fakemcp' call get_item '{\"id\":\"item-1\"}' 2>/dev/null")
printf '%s\n' "$out" | sed 's/^/     /'
expect_eq "get_item item-1 returns alpha" alpha "$(printf '%s' "$out" | jq -r .name 2>/dev/null)"

step "make start brings up the upstream and the gateway"
require_ports_free
out=$(run "make start")
printf '%s\n' "$out" | grep waiting | sed 's/^/     /'
expect_contains "upstream answered" "$UPSTREAM ok" "$out"
expect_contains "gateway answered" "http://localhost:8790/healthz ok" "$out"
status=$(run "docker ps --filter name=writ- --format '{{.Names}} {{.State}}'")
printf '%s\n' "$status" | sed 's/^/     /'
expect_contains "writ-gateway-1 is running" "writ-gateway-1 running" "$status"

step "The gateway's health endpoint answers"
out=$(run "curl -s http://localhost:8790/healthz")
printf '     %s\n' "$out"
expect_eq "healthz says ok" ok "$out"

step "curl: open an MCP session with the gateway"
MCP_URL=$GATEWAY
mcp_init
expect_eq "initialize returned a session ID" yes "$([ -n "$SID" ] && echo yes || echo no)"
expect_eq "initialized notification accepted" 202 "$INIT_CODE"
GW_SID=$SID

step "The gateway identifies itself as writ"
printf '     serverInfo: %s\n' "$(printf '%s' "$INIT_RESP" | jq -c .result.serverInfo)"
expect_eq "serverInfo.name is writ (not the upstream's name)" writ "$(printf '%s' "$INIT_RESP" | jq -r .result.serverInfo.name)"

step "tools/list through the gateway is identical to the upstream's"
mcp_rpc 3 tools/list '{}' "$GW_SID"
gw_json=$(printf '%s' "$RESP" | jq -S '.result.tools | sort_by(.name)')
MCP_URL=$UPSTREAM
mcp_init >/dev/null 2>&1
mcp_rpc 3 tools/list '{}'
up_json=$(printf '%s' "$RESP" | jq -S '.result.tools | sort_by(.name)')
MCP_URL=$GATEWAY
SID=$GW_SID
expect_eq "five tools via the gateway" 5 "$(printf '%s' "$gw_json" | jq length)"
expect_eq "names, schemas, and annotations match exactly" "$up_json" "$gw_json"

step "A write through the gateway lands on the upstream"
mcp_tool create_item '{"name":"gamma"}'
expect_eq "created gamma via the gateway" gamma "$(printf '%s' "$RESP" | jq -r .result.structuredContent.name)"
out=$(run "./bin/mcpprobe -url $UPSTREAM call list_items")
names=$(printf '%s' "$out" | jq -c '[.items[].name]')
printf '     %s\n' "$names"
expect_contains "reading the upstream directly shows gamma" '"gamma"' "$names"

step "Upstream tool errors pass through unchanged (negative case)"
mcp_tool get_item '{"id":"nope"}'
expect_eq "result.isError is true" true "$(printf '%s' "$RESP" | jq .result.isError)"
expect_eq "the upstream's message is preserved" 'item "nope" not found' "$(printf '%s' "$RESP" | jq -r '.result.content[0].text')"

step "An unknown tool is a protocol error (negative case)"
mcp_tool drop_database '{}'
expect_eq "JSON-RPC error -32602" -32602 "$(printf '%s' "$RESP" | jq .error.code)"

step "With the upstream stopped, calls fail with a clear tool error (negative case)"
run "docker compose stop fakemcp" | tail -n 1 | sed 's/^/     /'
mcp_tool list_items '{}'
expect_eq "result.isError is true" true "$(printf '%s' "$RESP" | jq .result.isError)"
expect_contains "message names the upstream" 'writ: upstream \"fake\" is unavailable' "$RESP"
out=$(curl -s http://localhost:8790/healthz)
expect_eq "the gateway itself stays up" ok "$out"

step "When the upstream returns, the same session works again"
run "docker compose start fakemcp" | tail -n 1 | sed 's/^/     /'
show "until curl -s -o /dev/null $UPSTREAM; do sleep 0.25; done"
for _ in $(seq 1 40); do curl -s -o /dev/null "$UPSTREAM" && break; sleep 0.25; done
mcp_tool list_items '{}'
expect_eq "call succeeds on the same gateway session" "" "$(printf '%s' "$RESP" | jq -r '.result.isError // empty')"
expect_eq "fresh upstream state (gamma is gone)" '["alpha","beta"]' "$(printf '%s' "$RESP" | jq -c '[.result.structuredContent.items[].name]')"

step "The gateway logged the outage and the reconnect"
logs=$(run "docker compose logs --no-log-prefix gateway")
printf '%s\n' "$logs" | grep -E 'unavailable|reconnecting|connected to upstream' | cut -c1-140 | sed 's/^/     /'
expect_contains "logged the lost session" "upstream session lost; reconnecting" "$logs"
expect_contains "logged the outage" "upstream unavailable" "$logs"
expect_eq "connected twice (startup + reconnect)" 2 "$(printf '%s\n' "$logs" | grep -c 'connected to upstream')"

if [ "${KEEP_RUNNING:-0}" = 1 ]; then
	step "Leave the servers running"
	note "KEEP_RUNNING=1; stop them with: make stop"
else
	step "make stop removes both servers"
	run "make stop" >/dev/null
	for url in "$UPSTREAM" "$GATEWAY"; do
		show "curl -s -o /dev/null -w '%{http_code}' $url"
		code=$(curl -s -o /dev/null -w '%{http_code}' "$url")
		printf '     %s\n' "$code"
		expect_eq "nothing listening at $url (000)" 000 "$code"
	done
fi

summary
