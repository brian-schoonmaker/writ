#!/usr/bin/env bash
# Slice 0: skeleton, fake upstream, mcpprobe, Docker lifecycle.
# Human-readable version: docs/slices/00-skeleton.md
#
#   make validate SLICE=0
#
# Env: SKIP_GO_TEST=1 skips `go test` (CI runs it separately).
#      KEEP_RUNNING=1 leaves the Docker servers up at the end.

. "$(dirname "$0")/lib.sh"
require go docker curl jq lsof

printf '%sSlice 0 validation%s\n' "$B" "$RST"

step "Unit tests pass"
if [ "${SKIP_GO_TEST:-0}" = 1 ]; then
	note "skipped (SKIP_GO_TEST=1)"
else
	expect_ok "go test -race ./..." "go test -race ./..."
fi

step "Binaries build"
expect_ok "go build" "go build -o bin/ ./cmd/..."

step "mcpprobe lists the fake upstream's five tools with the expected hints"
tools=$(run "./bin/mcpprobe -cmd ./bin/fakemcp tools 2>/dev/null")
printf '%s\n' "$tools" | sed 's/^/     /'
expect_eq "five tools listed" 5 "$(printf '%s\n' "$tools" | tail -n +2 | grep -c .)"
expect_eq "list_items is read-only" "true" "$(printf '%s\n' "$tools" | awk '$1=="list_items"{print $2}')"
expect_eq "create_item is non-destructive" "false false" "$(printf '%s\n' "$tools" | awk '$1=="create_item"{print $2" "$3}')"
expect_eq "delete_item is destructive" "true" "$(printf '%s\n' "$tools" | awk '$1=="delete_item"{print $3}')"
expect_eq "reset_store has no annotations" "- -" "$(printf '%s\n' "$tools" | awk '$1=="reset_store"{print $2" "$3}')"

step "A tool call over stdio round-trips"
out=$(run "./bin/mcpprobe -cmd ./bin/fakemcp call get_item '{\"id\":\"item-1\"}' 2>/dev/null")
printf '%s\n' "$out" | sed 's/^/     /'
expect_eq "get_item item-1 returns alpha" "alpha" "$(printf '%s' "$out" | jq -r .name 2>/dev/null)"

step "A failing tool call exits non-zero (negative case)"
show "./bin/mcpprobe -cmd ./bin/fakemcp call get_item '{\"id\":\"nope\"}'"
out=$(./bin/mcpprobe -cmd ./bin/fakemcp call get_item '{"id":"nope"}' 2>&1)
code=$?
printf '%s\n' "$out" | sed 's/^/     /' | tail -n 4
expect_eq "exit code is 1" 1 "$code"
expect_contains "error says not found" 'not found' "$out"

step "make start brings up the Docker servers"
owner=$(port_owner 8090)
case "$owner" in
"" | com.docke* | docker*) ;;
*)
	fail "port 8090 is free for Docker" "held by $owner; stop it (e.g. Ctrl-C a 'make fake-http') and re-run"
	summary
	exit 1
	;;
esac
out=$(run "make start")
printf '%s\n' "$out" | tail -n 1 | sed 's/^/     /'
expect_contains "server answered" "ok" "$(printf '%s' "$out" | tail -n 1)"
status=$(run "docker ps --filter name=writ-fakemcp-1 --format '{{.Names}} {{.State}}'")
printf '%s\n' "$status" | sed 's/^/     /'
expect_contains "writ-fakemcp-1 is running" "writ-fakemcp-1 running" "$status"

step "A plain GET is rejected (why curl needs the MCP handshake)"
show "curl -s $MCP_URL"
out=$(curl -s "$MCP_URL")
printf '     %s\n' "$out"
expect_contains "GET without a session is a Bad Request" "GET requires an Mcp-Session-Id header" "$out"

step "curl: open an MCP session"
mcp_init
expect_eq "initialize returned a session ID" "yes" "$([ -n "$SID" ] && echo yes || echo no)"
expect_eq "initialized notification accepted" 202 "$INIT_CODE"

step "curl: tools/list shows five tools"
mcp_rpc 2 tools/list '{}'
expect_eq "five tools" 5 "$(printf '%s' "$RESP" | jq '.result.tools | length')"

step "curl: create an item"
mcp_tool create_item '{"name":"gamma"}'
expect_eq "created item is named gamma" gamma "$(printf '%s' "$RESP" | jq -r .result.structuredContent.name)"

step "State is shared across sessions and clients"
out=$(run "./bin/mcpprobe -url $MCP_URL call list_items")
names=$(printf '%s' "$out" | jq -c '[.items[].name]')
printf '     %s\n' "$names"
expect_contains "mcpprobe sees gamma" '"gamma"' "$names"

step "curl: a tool error is reported in the result (negative case)"
mcp_tool get_item '{"id":"nope"}'
expect_eq "HTTP status is still 200" 200 "$RESP_CODE"
expect_eq "result.isError is true" true "$(printf '%s' "$RESP" | jq .result.isError)"

step "curl: an unknown session is rejected (negative case)"
mcp_rpc 5 tools/list '{}' bogus
expect_eq "HTTP 404" 404 "$RESP_CODE"

step "make restart resets in-memory state and invalidates old sessions"
out=$(run "make restart")
printf '%s\n' "$out" | tail -n 1 | sed 's/^/     /'
out=$(run "./bin/mcpprobe -url $MCP_URL call list_items")
names=$(printf '%s' "$out" | jq -c '[.items[].name]')
printf '     %s\n' "$names"
expect_eq "back to seed data" '["alpha","beta"]' "$names"
mcp_rpc 6 tools/list '{}'
expect_eq "old session ID now returns 404" 404 "$RESP_CODE"

if [ "${KEEP_RUNNING:-0}" = 1 ]; then
	step "Leave the servers running"
	note "KEEP_RUNNING=1; stop them with: make stop"
else
	step "make stop removes the servers"
	run "make stop" >/dev/null
	show "curl -s -o /dev/null -w '%{http_code}' $MCP_URL"
	code=$(curl -s -o /dev/null -w '%{http_code}' "$MCP_URL")
	printf '     %s\n' "$code"
	expect_eq "nothing listening (000)" 000 "$code"
fi

summary
