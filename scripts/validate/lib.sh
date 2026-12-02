# Shared helpers for slice validation scripts. Source it; don't run it.
#
# Every helper prints the exact command it runs, so the output doubles as a
# copy-pasteable record of how to check things by hand. Compatible with the
# bash 3.2 that ships with macOS.

set -uo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/../.." || exit 1

# GNU make prints "Entering/Leaving directory" when nested (e.g. a script run
# via `make validate` that itself runs `make start`); keep output clean.
export MAKEFLAGS=--no-print-directory

if [ -t 1 ]; then
	B=$'\033[1m' DIM=$'\033[2m' GRN=$'\033[32m' RED=$'\033[31m' YEL=$'\033[33m' RST=$'\033[0m'
else
	B='' DIM='' GRN='' RED='' YEL='' RST=''
fi

PASSED=0
FAILED=0

MCP_URL=${MCP_URL:-http://localhost:8090/mcp}
MCP_PROTOCOL=2025-11-25

# step TITLE: start a numbered section.
STEP=0
step() {
	STEP=$((STEP + 1))
	printf '\n%s%d. %s%s\n' "$B" "$STEP" "$*" "$RST"
}

# show CMD: print a command without running it. Goes to stderr so callers can
# capture a command's output with $(run ...) and still see the command.
show() { printf '%s$ %s%s\n' "$DIM" "$*" "$RST" >&2; }

# run CMD: print a command, run it, and echo its combined output.
run() {
	show "$1"
	eval "$1" 2>&1
}

pass() { PASSED=$((PASSED + 1)); printf '   %sPASS%s %s\n' "$GRN" "$RST" "$1"; }
fail() { FAILED=$((FAILED + 1)); printf '   %sFAIL%s %s\n' "$RED" "$RST" "$1"; [ $# -gt 1 ] && printf '        %s\n' "$2"; }
note() { printf '   %sNOTE%s %s\n' "$YEL" "$RST" "$*"; }

# expect_eq DESC EXPECTED ACTUAL
expect_eq() {
	if [ "$2" = "$3" ]; then pass "$1"; else fail "$1" "expected: $2 | got: $3"; fi
}

# expect_contains DESC NEEDLE HAYSTACK
expect_contains() {
	case "$3" in
	*"$2"*) pass "$1" ;;
	*) fail "$1" "expected output to contain: $2" ;;
	esac
}

# expect_ok DESC CMD: pass if CMD exits 0.
expect_ok() {
	local out
	out=$(run "$2")
	local code=$?
	[ -n "$out" ] && printf '%s\n' "$out" | sed 's/^/     /' | tail -n 15
	if [ $code -eq 0 ]; then pass "$1"; else fail "$1" "exit code $code"; fi
}

require() {
	local missing=0
	for bin in "$@"; do
		command -v "$bin" >/dev/null 2>&1 || { printf '%smissing required tool: %s%s\n' "$RED" "$bin" "$RST"; missing=1; }
	done
	[ $missing -eq 0 ] || exit 2
}

# --- MCP over streamable HTTP (see docs/curl.md) ---

MCP_HEADERS="-H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream'"

# mcp_init: open a session against $MCP_URL. Sets SID, and INIT_RESP to the
# initialize result. Prints both curls.
mcp_init() {
	local body='{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"'"$MCP_PROTOCOL"'","capabilities":{},"clientInfo":{"name":"validate","version":"0"}}}'
	show "curl -s -i $MCP_URL $MCP_HEADERS -d '$body'"
	local raw
	raw=$(eval "curl -s -i $MCP_URL $MCP_HEADERS -d '$body'")
	SID=$(printf '%s\n' "$raw" | awk 'tolower($1)=="mcp-session-id:" {print $2}' | tr -d '\r')
	INIT_RESP=$(printf '%s\n' "$raw" | tail -n 1)
	printf '     %s\n     SID=%s\n' "$(printf '%s' "$INIT_RESP" | cut -c1-200)" "$SID"

	local note_body='{"jsonrpc":"2.0","method":"notifications/initialized"}'
	show "curl -s -o /dev/null -w '%{http_code}' $MCP_URL $MCP_HEADERS -H 'Mcp-Session-Id: $SID' -d '$note_body'"
	INIT_CODE=$(eval "curl -s -o /dev/null -w '%{http_code}' $MCP_URL $MCP_HEADERS -H 'Mcp-Session-Id: $SID' -d '$note_body'")
	printf '     %s\n' "$INIT_CODE"
}

# mcp_rpc ID METHOD PARAMS_JSON [SESSION]: print and run one JSON-RPC call;
# the response body is left in RESP and the HTTP status in RESP_CODE.
mcp_rpc() {
	local sid=${4:-$SID}
	local body='{"jsonrpc":"2.0","id":'"$1"',"method":"'"$2"'","params":'"$3"'}'
	show "curl -s $MCP_URL $MCP_HEADERS -H 'Mcp-Session-Id: $sid' -d '$body'"
	local raw
	raw=$(eval "curl -s -w '\n%{http_code}' $MCP_URL $MCP_HEADERS -H 'Mcp-Session-Id: $sid' -d '$body'")
	RESP_CODE=${raw##*$'\n'}
	RESP=${raw%$'\n'*}
	printf '     [%s] %s\n' "$RESP_CODE" "$(printf '%s' "$RESP" | cut -c1-200)"
}

# mcp_tool NAME ARGS_JSON: tools/call shortcut.
mcp_tool() {
	mcp_rpc $((STEP * 100 + RANDOM % 100)) tools/call '{"name":"'"$1"'","arguments":'"$2"'}'
}

# --- Docker lifecycle ---

# port_owner PORT: print what is listening on PORT, if anything.
port_owner() { lsof -nP -iTCP:"$1" -sTCP:LISTEN 2>/dev/null | awk 'NR==2 {print $1" (pid "$2")"}'; }

# Ports the Docker servers publish (see docker-compose.yml).
SERVER_PORTS="8181 8090 8790 8091 8791 9790 9791 8793 9793 16686 8804"

# require_ports_free [PORT...]: stop early, naming the culprit, if a non-Docker
# process holds a port the Docker servers need.
require_ports_free() {
	local p owner
	for p in ${*:-$SERVER_PORTS}; do
		owner=$(port_owner "$p")
		case "$owner" in
		"" | com.docke* | docker*) ;;
		*)
			fail "port $p is free for Docker" "held by $owner; stop it and re-run"
			summary
			exit 1
			;;
		esac
	done
	pass "ports ${*:-$SERVER_PORTS} are free for Docker"
}

summary() {
	printf '\n%s' "$B"
	if [ $FAILED -eq 0 ]; then
		printf '%sAll %d checks passed.%s\n' "$GRN" "$PASSED" "$RST"
	else
		printf '%s%d of %d checks failed.%s\n' "$RED" "$FAILED" $((PASSED + FAILED)) "$RST"
	fi
	[ $FAILED -eq 0 ]
}
