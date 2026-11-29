#!/usr/bin/env bash
# Slice 13: short-lived upstream credentials. The gateway rotates the
# credential it presents to the upstream; old credentials die; agents never
# notice.
# Human-readable version: docs/slices/13-short-lived-credentials.md
#
#   make validate SLICE=13
#
# Uses the Docker Render simulator's token endpoint (15-second keys) and
# runs its own gateway on :8798/:9798. Takes about two minutes: it waits for
# keys to expire.
#
# Env: SKIP_GO_TEST=1 skips `go test` (CI runs it separately).
#      KEEP_RUNNING=1 leaves the Docker servers running at the end.

. "$(dirname "$0")/lib.sh"

SIM=http://localhost:8091
GW=http://localhost:8798/mcp
ADMIN=http://localhost:9798
STS_ID=writ-gateway
STS_SECRET=sts_dev_secret_not_a_secret
TMP=$(mktemp -d)
GW_PID=""
ROT_PID=""
cleanup() {
	[ -n "$ROT_PID" ] && kill "$ROT_PID" 2>/dev/null
	[ -n "$GW_PID" ] && kill "$GW_PID" 2>/dev/null
	rm -rf "$TMP"
}
trap cleanup EXIT

printf '%sSlice 13 validation%s\n' "$B" "$RST"
require go docker curl jq

mint() { curl -s -u "$STS_ID:$STS_SECRET" -d grant_type=client_credentials "$SIM/oauth/token"; }
# sim_status KEY: HTTP status of an MCP initialize sent straight to the simulator with KEY.
sim_status() {
	curl -s -o /dev/null -w '%{http_code}' "$SIM/mcp" -H "Authorization: Bearer $1" \
		-H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
		-d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"validate","version":"0"}}}'
}
fp() { printf '%s' "$1" | shasum -a 256 | cut -c1-12; }
cred() { curl -s "$ADMIN/credentials"; }

# start_gateway FLAGS...: run a fresh gateway in front of the simulator.
start_gateway() {
	[ -n "$GW_PID" ] && { kill "$GW_PID" 2>/dev/null; wait "$GW_PID" 2>/dev/null; }
	rm -rf "$TMP/gw" && mkdir -p "$TMP/gw"
	WRIT_POLICY_BUNDLE="$TMP/bundle.tar.gz" WRIT_UPSTREAM_CLIENT_SECRET=$STS_SECRET ./bin/writ serve \
		-upstream-preset render -upstream-url "$SIM/mcp" -listen :8798 -admin-listen 127.0.0.1:9798 \
		-audit-db "$TMP/gw/audit.db" -identity-dir "$TMP/gw" -policy-config deploy/opa/local.yaml "$@" >"$TMP/gw.log" 2>&1 &
	GW_PID=$!
	# The MCP listener comes up after the admin API (once the upstream answers).
	for _ in $(seq 1 80); do curl -s -o /dev/null http://localhost:8798/healthz && return; sleep 0.25; done
}

# One agent MCP session, kept open across rotations.
open_session() {
	SID=$(curl -s -D - -o /dev/null "$GW" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
		-d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"agent","version":"0"}}}' |
		tr -d '\r' | awk -F': ' 'tolower($1)=="mcp-session-id"{print $2}')
	curl -s -o /dev/null "$GW" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' -H "Mcp-Session-Id: $SID" \
		-d '{"jsonrpc":"2.0","method":"notifications/initialized"}'
}
# agent_call: list_services in the open session; prints "ok" or the error.
agent_call() {
	curl -s "$GW" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' -H "Mcp-Session-Id: $SID" \
		-d '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_services","arguments":{}}}' |
		jq -r 'if .result.isError then .result.content[0].text elif .result then "ok" else (.error.message // "no response") end'
}

step "Unit tests pass (credential sources, refresh-and-retry, token endpoint)"
if [ "${SKIP_GO_TEST:-0}" = 1 ]; then
	note "skipped (SKIP_GO_TEST=1)"
else
	expect_ok "go test -race ./internal/upstream/... ./internal/rendersim/... ./internal/controller/..." "go test -race ./internal/upstream/... ./internal/rendersim/... ./internal/controller/..."
fi

step "The simulator's token endpoint mints 15-second keys"
expect_ok "go build" "go build -o bin/ ./cmd/..."
run "make start" >/dev/null
go run ./cmd/writ policy build -out "$TMP/bundle.tar.gz" >/dev/null
show "curl -u writ-gateway:… -d grant_type=client_credentials $SIM/oauth/token"
resp=$(mint)
printf '     %s\n' "$(printf '%s' "$resp" | jq -c '.access_token |= (.[0:12] + "…")')"
expect_eq "Bearer token, expires_in 15" "Bearer 15" "$(printf '%s' "$resp" | jq -r '"\(.token_type) \(.expires_in)"')"
expect_eq "wrong client secret: 401 invalid_client" invalid_client "$(curl -s -u "$STS_ID:wrong" -d grant_type=client_credentials "$SIM/oauth/token" | jq -r .error)"

step "A stolen key dies on its own"
STOLEN=$(printf '%s' "$resp" | jq -r .access_token)
expect_eq "works right away (200)" 200 "$(sim_status "$STOLEN")"
show "sleep 16   # past its 15-second lifetime"
sleep 16
expect_eq "rejected once expired (401)" 401 "$(sim_status "$STOLEN")"

step "A gateway with short-lived credentials: one agent session across several rotations"
show "writ serve -upstream-preset render -upstream-oauth-token-url $SIM/oauth/token -upstream-oauth-client-id writ-gateway …"
start_gateway -upstream-oauth-token-url "$SIM/oauth/token" -upstream-oauth-client-id "$STS_ID"
expect_contains "gateway got a short-lived credential at startup" 'upstream credential refreshed" source=oauth' "$(cat "$TMP/gw.log")"
FIRST=$(cred | jq -r .credential.fingerprint)
open_session
fails=0
fps="$FIRST"
for i in $(seq 1 32); do
	r=$(agent_call)
	[ "$r" = ok ] || { fails=$((fails + 1)); note "call $i: $r"; }
	fps="$fps $(cred | jq -r .credential.fingerprint)"
	sleep 1
done
distinct=$(printf '%s\n' $fps | sort -u | wc -l | tr -d ' ')
printf '     32 calls over ~32s in session %s…; credentials used: %s\n' "${SID:0:8}" "$distinct"
expect_eq "every agent call succeeded" 0 "$fails"
expect_eq "the gateway rotated at least twice (3+ credentials)" yes "$([ "$distinct" -ge 3 ] && echo yes || echo no)"
expect_eq "rotation happened before expiry, not after a failure" "" "$(grep -c 'rejected the gateway' "$TMP/gw.log" | grep -v '^0$')"
keys=$(curl -s -u "$STS_ID:$STS_SECRET" "$SIM/oauth/keys")
expect_eq "the gateway's first credential is now dead" expired "$(printf '%s' "$keys" | jq -r --arg f "$FIRST" '.keys[] | select(.fingerprint == $f) | .status')"

step "/credentials shows source, fingerprint, and expiry, never the credential"
c=$(run "curl -s $ADMIN/credentials")
printf '     %s\n' "$(printf '%s' "$c" | jq -c '.credential | {source, fingerprint, expires, refreshes}')"
expect_contains "source is the token endpoint" "\"source\":\"oauth $SIM/oauth/token\"" "$c"
expect_eq "no key material (no rnd_ prefix anywhere)" 0 "$(printf '%s' "$c" | grep -c rnd_)"

step "Incident: every key is revoked; the agent still doesn't notice"
show "curl -u writ-gateway:… -X POST $SIM/oauth/revoke"
expect_contains "all keys revoked" '"revoked":' "$(curl -s -u "$STS_ID:$STS_SECRET" -X POST "$SIM/oauth/revoke")"
before=$(cred | jq -r .credential.fingerprint)
expect_eq "the next agent call succeeds (gateway retried with a new key)" ok "$(agent_call)"
expect_eq "with a different credential" yes "$([ "$(cred | jq -r .credential.fingerprint)" != "$before" ] && echo yes || echo no)"

step "File credentials: an external rotator (like Vault Agent) swaps the file"
mint | jq -r .access_token >"$TMP/key"
start_gateway -upstream-token-file "$TMP/key"
( while true; do sleep 8; mint | jq -r .access_token >"$TMP/key.new" && mv "$TMP/key.new" "$TMP/key"; done ) &
ROT_PID=$!
open_session
fails=0
for i in $(seq 1 24); do
	r=$(agent_call)
	[ "$r" = ok ] || { fails=$((fails + 1)); note "call $i: $r"; }
	sleep 1
done
expect_eq "24 calls over ~24s while the file rotated: all succeeded" 0 "$fails"
expect_contains "the gateway noticed rotations" 'upstream credential rotated" source=file' "$(cat "$TMP/gw.log")"
show "stop the rotator and let the last key expire"
kill "$ROT_PID" 2>/dev/null
wait "$ROT_PID" 2>/dev/null
ROT_PID=""
sleep 16
expect_contains "with an expired key, calls fail clearly" "rejected" "$(agent_call)"
expect_eq "but the gateway stays up" ok "$(curl -s "$ADMIN/healthz")"
mint | jq -r .access_token >"$TMP/key.new" && mv "$TMP/key.new" "$TMP/key"
show "write a fresh key to the file (no restart)"
recovered=no
for _ in $(seq 1 10); do [ "$(agent_call)" = ok ] && { recovered=yes; break; }; sleep 1; done
expect_eq "calls work again without restarting the gateway" yes "$recovered"

step "Bad configuration is refused (negative cases)"
out=$(WRIT_UPSTREAM_CLIENT_SECRET='' ./bin/writ serve -upstream-preset render -upstream-url "$SIM/mcp" -upstream-oauth-token-url "$SIM/oauth/token" -upstream-oauth-client-id x 2>&1)
expect_contains "token endpoint without a client secret" "needs -upstream-oauth-client-id and the secret" "$out"
out=$(./bin/writ serve -upstream-preset render -upstream-token-file "$TMP/key" -upstream-oauth-token-url "$SIM/oauth/token" 2>&1)
expect_contains "two credential sources at once" "use one of -upstream-token-env, -upstream-token-file, or -upstream-oauth-token-url" "$out"
out=$(WRIT_UPSTREAM_CLIENT_SECRET=wrong ./bin/writ serve -upstream-preset render -upstream-url "$SIM/mcp" -listen :8797 -upstream-oauth-token-url "$SIM/oauth/token" -upstream-oauth-client-id "$STS_ID" 2>&1)
expect_contains "a gateway that can't get a credential fails fast" "invalid_client" "$out"

step "Stop"
kill "$GW_PID" 2>/dev/null
wait "$GW_PID" 2>/dev/null
GW_PID=""
expect_eq "gateway is down (000)" 000 "$(curl -s -o /dev/null -w '%{http_code}' "$ADMIN/healthz")"
if [ "${KEEP_RUNNING:-0}" = 1 ]; then
	note "KEEP_RUNNING=1; stop the Docker servers with: make stop"
else
	run "make stop" >/dev/null
fi

summary
