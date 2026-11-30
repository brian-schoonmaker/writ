#!/usr/bin/env bash
# Slice 15: hardening. A tamper-evident (hash-chained, signed) audit log with
# `writ audit verify`, OpenTelemetry traces of every tool call, and a threat
# model.
# Human-readable version: docs/slices/15-hardening.md
#
#   make validate SLICE=15
#
# Starts its own gateway (fresh audit log, signing key in a separate
# directory) on :8798/:9798 in front of the Docker Render simulator, and uses
# the Docker Render gateway and Jaeger for tracing.
#
# Env: SKIP_GO_TEST=1 skips `go test` (CI runs it separately).
#      KEEP_RUNNING=1 leaves the Docker servers running at the end.

. "$(dirname "$0")/lib.sh"

GW=http://localhost:8798/mcp
ADMIN=http://localhost:9798
JAEGER=http://localhost:16686
TMP=$(mktemp -d)
GW_PID=""
cleanup() {
	[ -n "$GW_PID" ] && kill "$GW_PID" 2>/dev/null
	rm -rf "$TMP"
}
trap cleanup EXIT

printf '%sSlice 15 validation%s\n' "$B" "$RST"
require go docker curl jq sqlite3

call() { # call TOKEN TOOL [ARGS]: print the tool's text or error
	./bin/mcpprobe -url "$GW" -token "$1" call "$2" "${3:-{\}}" 2>&1 | jq -r '.[0].text' 2>/dev/null
}
verify() { ./bin/writ audit verify "$@" 2>&1; }
# snapshot NAME: a consistent copy of the live audit file, to tamper with.
snapshot() { sqlite3 "$TMP/data/audit.db" ".backup '$TMP/$1.db'"; }

step "Unit tests pass (hash chain, tampering, tracing)"
if [ "${SKIP_GO_TEST:-0}" = 1 ]; then
	note "skipped (SKIP_GO_TEST=1)"
else
	expect_ok "go test -race (audit, telemetry, gateway)" "go test -race ./internal/audit/... ./internal/telemetry/... ./internal/gateway/..."
fi

step "Start the servers and a fresh gateway (signing key kept apart from the log)"
expect_ok "go build" "go build -o bin/ ./cmd/..."
run "make start" >/dev/null
mkdir -p "$TMP/data" "$TMP/keys"
go run ./cmd/writ policy build -out "$TMP/bundle.tar.gz" >/dev/null
show "writ serve ... -audit-db $TMP/data/audit.db -audit-key $TMP/keys/audit-signing.key"
WRIT_POLICY_BUNDLE="$TMP/bundle.tar.gz" RENDER_API_KEY=rnd_sim_demo_key_not_a_secret ./bin/writ serve \
	-upstream-preset render -upstream-url http://localhost:8091/mcp -listen :8798 \
	-audit-db "$TMP/data/audit.db" -audit-key "$TMP/keys/audit-signing.key" -audit-head-interval 1s \
	-admin-listen 127.0.0.1:9798 -identity-dir "$TMP/keys" \
	-policy-config deploy/opa/local.yaml >"$TMP/gw.log" 2>&1 &
GW_PID=$!
for _ in $(seq 1 80); do curl -s -o /dev/null "http://localhost:8798/healthz" && break; sleep 0.25; done
expect_eq "gateway answers" ok "$(curl -s http://localhost:8798/healthz)"
expect_eq "the signing key is private (0600)" 600 "$(stat -c %a "$TMP/keys/audit-signing.key" 2>/dev/null || stat -f %Lp "$TMP/keys/audit-signing.key")"

step "Agents work; every finished call is sealed into the chain"
BOT=$(./bin/writ token issue -url "$ADMIN" -agent deploy-bot -for alice -scope render:destructive -q)
call "$BOT" list_services >/dev/null
call "$BOT" trigger_deploy '{"serviceId":"srv-sim-staging-api"}' >/dev/null
call "$BOT" trigger_deploy '{"serviceId":"srv-sim-prod-api"}' >/dev/null # denied, still audited
call "$BOT" get_service '{"serviceId":"srv-sim-staging-api"}' >/dev/null
call "$BOT" list_services >/dev/null
out=$(run "./bin/writ audit tail -url $ADMIN -json" | jq -r '"\(.seq) \(.tool) \(.outcome)"')
printf '%s\n' "$out" | sed 's/^/     /'
expect_eq "five calls, sealed in order (seq 1-5)" "1 2 3 4 5" "$(printf '%s\n' "$out" | cut -d' ' -f1 | xargs)"
HEAD=$(curl -s "$ADMIN/audit/head" | jq -r .head)
note "head: $HEAD"
expect_contains "the head is published in the gateway's log too" "audit head\" head=$HEAD" "$(sleep 1.5; cat "$TMP/gw.log")"

step "writ audit verify: the intact log passes"
out=$(verify -url "$ADMIN")
printf '%s\n' "$out" | sed 's/^/     /'
expect_contains "via the gateway: chain intact, signatures valid" "OK: 5 events sealed, chain intact, signatures valid." "$out"
curl -s "$ADMIN/audit/public-key" >"$TMP/audit.pub"
expect_contains "public key served as PEM" "BEGIN PUBLIC KEY" "$(cat "$TMP/audit.pub")"
snapshot copy
out=$(verify -db "$TMP/copy.db" -public-key "$TMP/audit.pub" -head "$HEAD")
expect_contains "offline, on a copy, with the public key and the saved head" "OK: 5 events sealed, chain intact, signatures valid." "$out"
expect_contains "without a key it says signatures weren't checked" "signatures NOT checked" "$(verify -db "$TMP/copy.db")"

step "Tampering with a copy is caught, and named"
snapshot edit
run "sqlite3 edit.db \"UPDATE events SET approver = 'mallory@example.net' WHERE seq = 2\"" >/dev/null
sqlite3 "$TMP/edit.db" "UPDATE events SET approver = 'mallory@example.net' WHERE seq = 2"
out=$(verify -db "$TMP/edit.db" -public-key "$TMP/audit.pub"); code=$?
printf '%s\n' "$out" | sed 's/^/     /'
expect_eq "an edited event fails (exit 1)" 1 "$code"
expect_contains "and is named" "seq 2 (event 2): changed" "$out"

snapshot del
run "sqlite3 del.db \"DELETE FROM events WHERE seq = 3\"" >/dev/null
sqlite3 "$TMP/del.db" "DELETE FROM events WHERE seq = 3"
out=$(verify -db "$TMP/del.db" -public-key "$TMP/audit.pub")
expect_contains "a deleted event breaks the chain" "missing: expected seq 3 next, found 4: 1 event(s) removed" "$out"

snapshot cut
run "sqlite3 cut.db \"DELETE FROM events WHERE seq > 3\"" >/dev/null
sqlite3 "$TMP/cut.db" "DELETE FROM events WHERE seq > 3"
expect_contains "deleting the newest events passes the chain alone..." "OK: 3 events sealed" "$(verify -db "$TMP/cut.db" -public-key "$TMP/audit.pub")"
expect_contains "...but not the head saved earlier" "truncated: the chain ends at seq 3 but reached seq 5 earlier" "$(verify -db "$TMP/cut.db" -public-key "$TMP/audit.pub" -head "$HEAD")"

# The token signing key is an Ed25519 key too, but not the audit key: as if
# someone rewrote the chain and re-signed it with a key of their own.
expect_contains "a signature by any other key is rejected (a re-signed chain)" "signature: signature doesn't match" "$(verify -db "$TMP/copy.db" -public-key "$TMP/keys/signing.key")"

step "Tampering with the live log: writ audit verify fails"
show "sqlite3 $TMP/data/audit.db \"UPDATE events SET args = '{\\\"serviceId\\\":\\\"srv-sim-staging-api\\\"}' WHERE seq = 3\""
sqlite3 "$TMP/data/audit.db" "UPDATE events SET args = '{\"serviceId\":\"srv-sim-staging-api\"}' WHERE seq = 3"
out=$(verify -url "$ADMIN"); code=$?
printf '%s\n' "$out" | sed 's/^/     /'
expect_eq "writ audit verify exits 1" 1 "$code"
expect_contains "the denied production deploy was disguised; verify names it" "seq 3 (event 3): changed" "$out"
call "$BOT" list_services >/dev/null
expect_contains "the gateway keeps sealing new calls on top" "6 sealed events" "$(verify -url "$ADMIN")"

step "OpenTelemetry: one trace per tool call, linked to its audit event"
expect_eq "Jaeger is up" 200 "$(curl -s -o /dev/null -w '%{http_code}' "$JAEGER/")"
MCP_URL=http://localhost:8791/mcp
TRACE=$(openssl rand -hex 16)
PARENT=$(openssl rand -hex 8)
note "the agent sends its own trace context: traceparent 00-$TRACE-$PARENT-01"
saved=$MCP_HEADERS
MCP_HEADERS="$MCP_HEADERS -H 'traceparent: 00-$TRACE-$PARENT-01'"
mcp_init >/dev/null
mcp_tool trigger_deploy '{"serviceId":"srv-sim-staging-api"}' >/dev/null
MCP_HEADERS=$saved
ev=$(./bin/writ audit tail -url http://localhost:9791 -n 1 -json)
expect_eq "the audit event records the agent's trace ID" "$TRACE" "$(printf '%s' "$ev" | jq -r .traceId)"
for _ in $(seq 1 40); do
	trace=$(curl -s "$JAEGER/api/traces/$TRACE")
	[ "$(printf '%s' "$trace" | jq '.data[0].spans | length' 2>/dev/null)" -ge 5 ] 2>/dev/null && break
	sleep 0.5
done
show "curl -s $JAEGER/api/traces/$TRACE"
spans=$(printf '%s' "$trace" | jq -r '.data[0].spans | sort_by(.startTime)[] | .operationName')
printf '%s\n' "$spans" | sed 's/^/     /'
expect_contains "the call" "tools/call trigger_deploy" "$spans"
expect_contains "resolving the target service" "writ.resolve" "$spans"
expect_contains "the policy decision" "writ.policy" "$spans"
expect_contains "the call to the upstream" "upstream tools/call trigger_deploy" "$spans"
expect_contains "and its HTTP request (which carries the traceparent on)" "HTTP POST" "$spans"
tag() { printf '%s' "$trace" | jq -r --arg op "$1" --arg k "$2" '.data[0].spans[] | select(.operationName == $op) | .tags[] | select(.key == $k) | .value'; }
expect_eq "the call span joins the agent's span" "$PARENT" "$(printf '%s' "$trace" | jq -r '.data[0].spans[] | select(.operationName == "tools/call trigger_deploy") | .references[0].spanID')"
expect_eq "and names the audit event" "$(printf '%s' "$ev" | jq -r .id)" "$(tag 'tools/call trigger_deploy' writ.audit.id)"
expect_eq "the policy span says allow" allow "$(tag writ.policy writ.decision)"
expect_eq "no arguments in spans (they stay in the redacted audit log)" 0 "$(printf '%s' "$trace" | grep -c 'srv-sim-staging-api')"

step "The threat model"
tm=$(cat docs/threat-model.md)
for c in "Agent tokens" "Policy" "Approvals" "Audit log" "Upstream credential" "Kubernetes" "Residual risks"; do
	expect_contains "covers: $c" "$c" "$tm"
done

if [ "${KEEP_RUNNING:-0}" = 1 ]; then
	step "Leave the servers running"
	note "KEEP_RUNNING=1; stop them with: make stop"
else
	step "make stop removes the servers"
	run "make stop" >/dev/null
	expect_eq "Jaeger is down (000)" 000 "$(curl -s -o /dev/null -w '%{http_code}' "$JAEGER/")"
fi

summary
