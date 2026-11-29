#!/usr/bin/env bash
# Slice 8: a second real upstream (third-party stdio MCP server), config only.
# Human-readable version: docs/slices/08-second-upstream.md
#
#   make validate SLICE=8
#
# Env: SKIP_GO_TEST=1 skips `go test` (CI runs it separately).
#      KEEP_RUNNING=1 leaves the Docker servers up at the end.
#
# Puts the "files" upstream in read-only mode by editing
# policies/writ/data.json for one step and restores it on exit; refuses to run
# if policies/ is dirty. Writes only /sandbox/validate.txt in the sandbox.

. "$(dirname "$0")/lib.sh"
require go docker curl jq lsof git

DATA=policies/writ/data.json
FGW=http://localhost:8793/mcp
export WRIT_ADMIN_URL=http://localhost:9793
PKG=/opt/fsmcp/node_modules/@modelcontextprotocol/server-filesystem/package.json
TMP=$(mktemp -d)
cleanup() {
	[ -f "$TMP/data.json" ] && cp "$TMP/data.json" "$DATA"
	rm -rf "$TMP"
}
trap cleanup EXIT

printf '%sSlice 8 validation%s\n' "$B" "$RST"

if [ -n "$(git status --porcelain -- policies/)" ]; then
	printf '%spolicies/ has uncommitted changes; commit or stash them first:%s\n' "$RED" "$RST"
	git status --short -- policies/
	exit 2
fi
cp "$DATA" "$TMP/data.json"

# fcall TOKEN TOOL ARGS: call through the files gateway; print the result text
# (or "DENIED: <reason>" / "ERROR: <upstream error>").
fcall() {
	local tok=()
	[ -n "$1" ] && tok=(-token "$1")
	./bin/mcpprobe -url "$FGW" "${tok[@]}" call "$2" "$3" 2>/dev/null |
		jq -r 'if type == "array" then (.[0].text | if startswith("writ: denied by policy: ") then "DENIED: " + .[24:] else "ERROR: " + . end) else (.content // tostring) end'
}

step "Unit tests pass"
if [ "${SKIP_GO_TEST:-0}" = 1 ]; then
	note "skipped (SKIP_GO_TEST=1)"
else
	expect_ok "go test -race ./..." "go test -race ./..."
fi

step "Binaries build"
expect_ok "go build" "go build -o bin/ ./cmd/..."

step "The third-party server is pinned"
expect_eq "package.json pins 2.3.0" 2.3.0 "$(jq -r '.dependencies["@modelcontextprotocol/server-filesystem"]' deploy/fs-gateway/package.json)"
expect_eq "lockfile resolves 2.3.0" 2.3.0 "$(jq -r '.packages["node_modules/@modelcontextprotocol/server-filesystem"].version' deploy/fs-gateway/package-lock.json)"
expect_contains "image installs with npm ci --ignore-scripts" "npm ci --ignore-scripts" "$(cat deploy/fs-gateway/Dockerfile)"

step "The files gateway is configured, not coded: generic stdio adapter, no preset"
cmd=$(run "docker compose config --format json | jq -r '.services[\"gateway-files\"].command | join(\" \")'")
printf '     %s\n' "$cmd"
expect_contains "spawns the third-party server over stdio" "-upstream-cmd=node /opt/fsmcp/node_modules/@modelcontextprotocol/server-filesystem/dist/index.js /sandbox" "$cmd"
case "$cmd" in *upstream-preset*) fail "no adapter preset" ;; *) pass "no adapter preset" ;; esac

step "make start brings up the files gateway"
require_ports_free
out=$(run "make start")
expect_contains "files gateway answered" "http://localhost:8793/healthz ok" "$out"
logs=$(docker compose logs gateway-files 2>&1)
expect_contains "the server started as a child process" "Secure MCP Filesystem Server running on stdio" "$logs"
expect_contains "all 16 tools synced" 'synced tools" upstream=files count=16' "$logs"
expect_eq "the running server is 2.3.0" 2.3.0 "$(docker compose exec -T gateway-files node -p "require('$PKG').version" 2>/dev/null | tr -d '\r')"

step "Tools are classified from the server's own annotations"
tools=$(run "./bin/mcpprobe -url $FGW tools")
expect_eq "16 tools" 16 "$(printf '%s\n' "$tools" | tail -n +2 | grep -c .)"
expect_eq "read_text_file is read-only" true "$(printf '%s\n' "$tools" | awk '$1=="read_text_file"{print $2}')"
expect_eq "write_file is destructive" true "$(printf '%s\n' "$tools" | awk '$1=="write_file"{print $3}')"
expect_eq "append_file is a non-destructive write" "false false" "$(printf '%s\n' "$tools" | awk '$1=="append_file"{print $2" "$3}')"

step "Anonymous reads work (allow_anonymous is true in the dev policy)"
out=$(fcall "" read_text_file '{"path":"/sandbox/README.md"}')
expect_contains "README read through Writ" "only place the filesystem MCP server" "$out"

step "The server's own sandbox still applies behind Writ (defense in depth)"
out=$(fcall "" read_text_file '{"path":"/etc/passwd"}')
printf '     %s\n' "$out"
expect_contains "reading outside /sandbox is refused by the server" "path outside allowed directories" "$out"

step "Token scopes apply to the new upstream unchanged"
READ=$(./bin/writ token issue -agent notes-bot -for alice -scope files:read -q)
WRITE=$(./bin/writ token issue -agent notes-bot -for alice -scope files:write -q)
DESTRUCTIVE=$(./bin/writ token issue -agent notes-bot -for alice -scope files:destructive -q)
expect_contains "files:read cannot write_file" "doesn't allow destructive tools on \"files\" (it grants: files:read)" \
	"$(fcall "$READ" write_file '{"path":"/sandbox/validate.txt","content":"x"}')"
expect_contains "files:write cannot write_file (destructive)" "(it grants: files:write)" \
	"$(fcall "$WRITE" write_file '{"path":"/sandbox/validate.txt","content":"x"}')"
expect_contains "files:destructive can write_file" "Successfully wrote to /sandbox/validate.txt" \
	"$(fcall "$DESTRUCTIVE" write_file '{"path":"/sandbox/validate.txt","content":"written by writ validation\n"}')"
expect_contains "files:write can append_file" "Successfully appended to /sandbox/validate.txt" \
	"$(fcall "$WRITE" append_file '{"path":"/sandbox/validate.txt","content":"appended\n"}')"
expect_eq "files:read reads the result" "written by writ validation
appended" "$(fcall "$READ" read_text_file '{"path":"/sandbox/validate.txt"}' | sed '/^$/d')"

step "Tokens from other gateways don't work here (negative case)"
RTOK=$(./bin/writ token issue -url http://localhost:9791 -agent notes-bot -scope '*' -q)
code=$(curl -s -o /dev/null -w '%{http_code}' "$FGW" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
	-H "Authorization: Bearer $RTOK" -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"v","version":"0"}}}')
expect_eq "a writ:render token gets 401 on writ:files" 401 "$code"

step "Read-only mode works on the new upstream (no restart)"
show "jq '.upstreams.files.mode = \"readonly\"' $DATA"
jq '.upstreams.files.mode = "readonly"' "$TMP/data.json" >"$DATA"
out=""
for _ in $(seq 1 40); do
	out=$(fcall "$WRITE" append_file '{"path":"/sandbox/validate.txt","content":"x\n"}')
	case "$out" in DENIED*) break ;; esac
	sleep 0.25
done
printf '     %s\n' "$out"
expect_eq "append denied in read-only mode" 'DENIED: upstream "files" is read-only; append_file is a write tool' "$out"
expect_contains "reads still work" "written by writ validation" "$(fcall "$READ" read_text_file '{"path":"/sandbox/validate.txt"}')"
cp "$TMP/data.json" "$DATA"
for _ in $(seq 1 40); do
	case "$(fcall "$WRITE" append_file '{"path":"/sandbox/validate.txt","content":"restored\n"}')" in Success*) break ;; esac
	sleep 0.25
done
expect_eq "policies/ back to its committed state" "" "$(git status --porcelain -- policies/)"

step "The audit log records the new upstream like any other"
events=$(run "curl -s '$WRIT_ADMIN_URL/audit/events?limit=200'")
expect_eq "every event is upstream files" files "$(printf '%s' "$events" | jq -r '[.events[].upstream] | unique | join(",")')"
expect_contains "classes recorded (read, write, destructive)" "destructive read write" \
	"$(printf '%s' "$events" | jq -r '[.events[].class | select(. != "")] | unique | join(" ")')"
expect_contains "agent and person recorded" '"agent":"notes-bot"' "$events"
expect_contains "the sandbox refusal recorded as a tool error" "path outside allowed directories" "$(printf '%s' "$events" | jq -r '.events[] | select(.outcome=="tool_error") | .error')"
render=$(curl -s 'http://localhost:9791/audit/events?limit=1000')
case "$render" in *read_text_file*) fail "files calls are not in the Render gateway's audit log" ;; *) pass "files calls are not in the Render gateway's audit log" ;; esac

step "The sandbox persists across a restart"
run "make restart" | tail -n 1 | sed 's/^/     /'
expect_contains "validate.txt survived" "written by writ validation" "$(fcall "" read_text_file '{"path":"/sandbox/validate.txt"}')"

if [ "${KEEP_RUNNING:-0}" = 1 ]; then
	step "Leave the servers running"
	note "KEEP_RUNNING=1; stop them with: make stop"
else
	step "make stop removes the servers (the sandbox volume is kept)"
	run "make stop" >/dev/null
	expect_eq "files gateway is down (000)" 000 "$(curl -s -o /dev/null -w '%{http_code}' http://localhost:8793/healthz)"
	note "restore the seed files with: make reset-data"
fi

summary
