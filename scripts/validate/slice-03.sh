#!/usr/bin/env bash
# Slice 3: audit log.
# Human-readable version: docs/slices/03-audit-log.md
#
#   make validate SLICE=3
#
# Env: SKIP_GO_TEST=1 skips `go test` (CI runs it separately).
#      KEEP_RUNNING=1 leaves the Docker servers up at the end.
#
# The script never deletes audit data. It notes the newest event ID first and
# checks only events recorded after it.

. "$(dirname "$0")/lib.sh"
require go docker curl jq lsof

RGW=http://localhost:8791/mcp
ADMIN=http://localhost:9791
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

printf '%sSlice 3 validation%s\n' "$B" "$RST"

step "Unit tests pass"
if [ "${SKIP_GO_TEST:-0}" = 1 ]; then
	note "skipped (SKIP_GO_TEST=1)"
else
	expect_ok "go test -race ./..." "go test -race ./..."
fi

step "Binaries build"
expect_ok "go build" "go build -o bin/ ./cmd/..."

step "writ audit tail needs a source (negative case)"
show "./bin/writ audit tail"
out=$(./bin/writ audit tail 2>&1)
code=$?
printf '     %s\n' "$out"
expect_eq "exit code is 1" 1 "$code"
expect_contains "says what is missing" "one of -url or -db is required" "$out"

step "An unusable audit path stops the gateway from starting (fail closed)"
show "./bin/writ serve -upstream-cmd ./bin/fakemcp -audit-db /nonexistent/dir/audit.db"
out=$(./bin/writ serve -upstream-cmd ./bin/fakemcp -audit-db /nonexistent/dir/audit.db 2>&1 | tail -n 1)
printf '     %s\n' "$out"
expect_contains "refuses to start without its audit log" "init audit db /nonexistent/dir/audit.db" "$out"

step "Over stdio, calls are recorded to a local file"
run "./bin/mcpprobe -cmd './bin/writ serve -upstream-cmd ./bin/fakemcp -upstream-name fake -audit-db $TMP/local.db' call create_item '{\"name\":\"gamma\"}' 2>/dev/null" >/dev/null
out=$(run "./bin/writ audit tail -db $TMP/local.db")
printf '%s\n' "$out" | sed 's/^/     /'
expect_contains "create_item recorded as ok" "create_item  ok" "$out"
expect_contains "client recorded" "mcpprobe/0.1.0" "$out"

step "make start brings up the servers with their audit logs"
require_ports_free
out=$(run "make start")
expect_contains "Render gateway answered" "http://localhost:8791/healthz ok" "$out"
logs=$(docker compose logs gateway-render 2>&1)
expect_contains "Render gateway enabled its audit log" 'audit log enabled" path=/data/audit.db' "$logs"

step "The admin API answers, and only on the host's loopback"
out=$(run "curl -s $ADMIN/healthz")
printf '     %s\n' "$out"
expect_eq "admin healthz says ok" ok "$out"
out=$(run "docker port writ-gateway-render-1 9791")
printf '     %s\n' "$out"
expect_eq "published on 127.0.0.1 only" "127.0.0.1:9791" "$out"

step "Note the newest existing event"
BASE=$(curl -s "$ADMIN/audit/events?limit=1" | jq '.events[-1].id // 0')
show "curl -s '$ADMIN/audit/events?limit=1' | jq '.events[-1].id // 0'"
printf '     BASE=%s\n' "$BASE"

step "Make five calls through the Render gateway"
MCP_URL=$RGW
mcp_init >/dev/null 2>&1
show "(session $SID) list_services, trigger_deploy, update_environment_variables, get_metrics, delete_everything"
mcp_tool list_services '{}' >/dev/null 2>&1
mcp_tool trigger_deploy '{"serviceId":"srv-sim-staging-api"}' >/dev/null 2>&1
mcp_tool update_environment_variables '{"serviceId":"srv-sim-staging-api","envVars":[{"key":"DB_PASSWORD","value":"hunter2"}]}' >/dev/null 2>&1
mcp_tool get_metrics '{"resourceId":"srv-sim-prod-api","metricTypes":["cpu_usage"]}' >/dev/null 2>&1
mcp_tool delete_everything '{}' >/dev/null 2>&1
pass "five calls made"

step "curl: the admin API lists exactly those calls, in order"
events=$(run "curl -s '$ADMIN/audit/events?after=$BASE'")
printf '%s' "$events" | jq -r '.events[] | "\(.id) \(.tool) \(.outcome)"' | sed 's/^/     /'
expect_eq "five new events" 5 "$(printf '%s' "$events" | jq '.events | length')"
expect_eq "tools and outcomes" \
	"list_services:ok trigger_deploy:ok update_environment_variables:ok get_metrics:tool_error delete_everything:protocol_error" \
	"$(printf '%s' "$events" | jq -r '[.events[] | "\(.tool):\(.outcome)"] | join(" ")')"
expect_eq "all from this session" "$SID" "$(printf '%s' "$events" | jq -r '[.events[].session] | unique | join(",")')"
expect_eq "client recorded" "validate/0" "$(printf '%s' "$events" | jq -r '.events[0].client')"
expect_eq "upstream recorded" render "$(printf '%s' "$events" | jq -r '.events[0].upstream')"
expect_contains "tool error text recorded" "get_metrics is not simulated" "$(printf '%s' "$events" | jq -r '.events[3].error')"
expect_contains "unknown tool error recorded" 'unknown tool \"delete_everything\"' "$events"

step "Secrets are redacted before they are stored"
args=$(printf '%s' "$events" | jq -c '.events[2].args')
printf '     %s\n' "$args"
expect_contains "env var key kept" '"key":"DB_PASSWORD"' "$args"
expect_contains "env var value redacted" '"value":"[REDACTED]"' "$args"
case "$(curl -s "$ADMIN/audit/events?limit=1000")" in
*hunter2*) fail "the secret appears nowhere in the audit API" ;;
*) pass "the secret appears nowhere in the audit API" ;;
esac

step "Filters narrow the results"
out=$(run "curl -s '$ADMIN/audit/events?after=$BASE&outcome=tool_error'")
expect_eq "outcome=tool_error returns get_metrics" get_metrics "$(printf '%s' "$out" | jq -r '[.events[].tool] | join(",")')"
out=$(run "curl -s '$ADMIN/audit/events?after=$BASE&tool=trigger_deploy'")
expect_eq "tool=trigger_deploy returns one event" 1 "$(printf '%s' "$out" | jq '.events | length')"
out=$(run "curl -s -o /dev/null -w '%{http_code}' '$ADMIN/audit/events?limit=abc'")
expect_eq "a bad query is a 400 (negative case)" 400 "$out"

step "writ audit tail shows the same calls"
out=$(run "./bin/writ audit tail -url $ADMIN -n 5")
printf '%s\n' "$out" | sed 's/^/     /'
expect_contains "table lists trigger_deploy" "trigger_deploy" "$out"
expect_contains "table shows the redaction" '"value":"[REDACTED]"' "$out"

step "writ audit tail -f prints new calls as they happen"
show "./bin/writ audit tail -url $ADMIN -n 0 -f -interval 200ms > out &  # then call list_deploys"
./bin/writ audit tail -url "$ADMIN" -n 1 -f -interval 200ms >"$TMP/follow.txt" 2>&1 &
tail_pid=$!
sleep 1
mcp_tool list_deploys '{"serviceId":"srv-sim-staging-api"}' >/dev/null 2>&1
sleep 1
kill "$tail_pid" 2>/dev/null
wait "$tail_pid" 2>/dev/null
sed 's/^/     /' "$TMP/follow.txt"
expect_contains "list_deploys appeared while following" "list_deploys" "$(cat "$TMP/follow.txt")"

step "An unreachable upstream is recorded as unavailable"
run "docker compose stop rendersim" | tail -n 1 | sed 's/^/     /'
mcp_tool list_services '{}' >/dev/null 2>&1
run "docker compose start rendersim" | tail -n 1 | sed 's/^/     /'
last=$(curl -s "$ADMIN/audit/events?limit=1")
expect_eq "last event is list_services:unavailable" "list_services:unavailable" "$(printf '%s' "$last" | jq -r '.events[0] | "\(.tool):\(.outcome)"')"

step "The audit log survives a restart"
run "make restart" | tail -n 1 | sed 's/^/     /'
count=$(curl -s "$ADMIN/audit/events?after=$BASE" | jq '.events | length')
printf '     events after BASE: %s\n' "$count"
expect_eq "all 7 events still there" 7 "$count"

if [ "${KEEP_RUNNING:-0}" = 1 ]; then
	step "Leave the servers running"
	note "KEEP_RUNNING=1; stop them with: make stop"
else
	step "make stop removes the servers (audit data is kept)"
	run "make stop" >/dev/null
	code=$(curl -s -o /dev/null -w '%{http_code}' "$ADMIN/healthz")
	expect_eq "admin API is down (000)" 000 "$code"
	vols=$(run "docker volume ls --format '{{.Name}}'")
	expect_contains "generic gateway's audit volume still exists" "writ_audit-generic" "$vols"
	expect_contains "Render gateway's audit volume still exists" "writ_audit-render" "$vols"
	note "delete them with: make reset-data"
fi

summary
