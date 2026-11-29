#!/usr/bin/env bash
# Slice 7: agent identity (short-lived Writ tokens).
# Human-readable version: docs/slices/07-agent-identity.md
#
#   make validate SLICE=7
#
# Env: SKIP_GO_TEST=1 skips `go test` (CI runs it separately).
#      KEEP_RUNNING=1 leaves the Docker servers up at the end.
#
# Turns off anonymous access by editing policies/writ/data.json for one step
# and restores it on exit; refuses to run if policies/ is dirty.

. "$(dirname "$0")/lib.sh"
require go docker curl jq lsof git

DATA=policies/writ/data.json
RGW=http://localhost:8791/mcp
export WRIT_ADMIN_URL=http://localhost:9791
TMP=$(mktemp -d)
cleanup() {
	[ -f "$TMP/data.json" ] && cp "$TMP/data.json" "$DATA"
	rm -rf "$TMP"
}
trap cleanup EXIT

printf '%sSlice 7 validation%s\n' "$B" "$RST"

if [ -n "$(git status --porcelain -- policies/)" ]; then
	printf '%spolicies/ has uncommitted changes; commit or stash them first:%s\n' "$RED" "$RST"
	git status --short -- policies/
	exit 2
fi
cp "$DATA" "$TMP/data.json"

INIT='{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"validate","version":"0"}}}'
H=(-H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream')

# session TOKEN: open a session (TOKEN may be empty) and print its ID.
session() {
	local auth=()
	[ -n "$1" ] && auth=(-H "Authorization: Bearer $1")
	local sid
	sid=$(curl -s -D - -o /dev/null "$RGW" "${H[@]}" "${auth[@]}" -d "$INIT" | awk 'tolower($1)=="mcp-session-id:" {print $2}' | tr -d '\r')
	curl -s -o /dev/null "$RGW" "${H[@]}" "${auth[@]}" -H "Mcp-Session-Id: $sid" -d '{"jsonrpc":"2.0","method":"notifications/initialized"}'
	printf '%s' "$sid"
}

# decide TOKEN SID TOOL ARGS: print "ok" or the tool error text.
decide() {
	local auth=()
	[ -n "$1" ] && auth=(-H "Authorization: Bearer $1")
	curl -s "$RGW" "${H[@]}" "${auth[@]}" -H "Mcp-Session-Id: $2" \
		-d '{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"'"$3"'","arguments":'"$4"'}}' |
		jq -r '.result | if .isError then .content[0].text else "ok" end'
}

claims() { printf '%s' "$1" | cut -d. -f2 | tr '_-' '/+' | base64 -d 2>/dev/null; }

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
expect_contains "identity tests present" "test_read_scope_denies_destructive" "$out"
case "$out" in *FAIL*) fail "no policy test fails" ;; *) pass "no policy test fails" ;; esac

step "make start brings up gateways that issue and verify tokens"
require_ports_free
out=$(run "make start")
expect_contains "Render gateway answered" "http://localhost:8791/healthz ok" "$out"
expect_contains "Render gateway enabled tokens" 'agent tokens enabled" audience=writ:render' "$(docker compose logs gateway-render 2>&1)"

step "The verification key is published as JWKS"
jwks=$(run "curl -s $WRIT_ADMIN_URL/.well-known/jwks.json")
printf '     %s\n' "$jwks"
expect_eq "one Ed25519 key for writ:render" "OKP Ed25519 EdDSA writ:render" "$(printf '%s' "$jwks" | jq -r '.keys[0] | "\(.kty) \(.crv) \(.alg) \(.kid)"')"

step "Issuing validates its input (negative cases)"
out=$(./bin/writ token issue -agent deploy-bot 2>&1)
expect_contains "scope is required" "-agent and -scope are required" "$out"
out=$(./bin/writ token issue -agent deploy-bot -scope render:admin 2>&1)
expect_contains "unknown scope rejected" 'invalid scope "render:admin"' "$out"
out=$(./bin/writ token issue -agent deploy-bot -scope render:read -ttl 48h 2>&1)
expect_contains "lifetime capped at 24h" "exceeds the maximum of 24h0m0s" "$out"
code=$(curl -s -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -d '{"agent":"x","scopes":["*"]}' "$WRIT_ADMIN_URL/tokens")
expect_eq "issuing without the X-Writ-Admin header is forbidden" 403 "$code"

step "Issue a read-only token for deploy-bot acting for alice"
show "./bin/writ token issue -agent deploy-bot -for alice -task 'check services' -scope render:read"
READ=$(./bin/writ token issue -agent deploy-bot -for alice -task 'check services' -scope render:read -q)
c=$(claims "$READ")
printf '     %s\n' "$c"
expect_eq "RFC 8693 delegation: sub=alice, act.sub=deploy-bot" "alice deploy-bot" "$(printf '%s' "$c" | jq -r '"\(.sub) \(.act.sub)"')"
expect_eq "audience and issuer are this gateway" "writ:render writ:render" "$(printf '%s' "$c" | jq -r '"\(.aud[0]) \(.iss)"')"
expect_eq "lifetime is 15 minutes" 900 "$(printf '%s' "$c" | jq '.exp - .iat')"
expect_eq "header says EdDSA" EdDSA "$(printf '%s' "$READ" | cut -d. -f1 | tr '_-' '/+' | base64 -d 2>/dev/null | jq -r .alg)"

step "With the read token: reads work, deploys are denied by scope (negative case)"
S=$(session "$READ")
expect_eq "list_services allowed" ok "$(decide "$READ" "$S" list_services '{}')"
out=$(decide "$READ" "$S" trigger_deploy '{"serviceId":"srv-sim-staging-api"}')
printf '     %s\n' "$out"
expect_eq "staging deploy denied by scope" \
	"writ: denied by policy: agent \"deploy-bot\"'s token doesn't allow destructive tools on \"render\" (it grants: render:read)" "$out"

step "A destructive-scope token can deploy staging, but not around protected environments"
DEPLOY=$(./bin/writ token issue -agent deploy-bot -for alice -task 'ship v2' -scope render:destructive -q)
S2=$(session "$DEPLOY")
expect_eq "staging deploy allowed" ok "$(decide "$DEPLOY" "$S2" trigger_deploy '{"serviceId":"srv-sim-staging-api"}')"
expect_contains "production deploy still denied" 'protected environment \"production\"' "$(decide "$DEPLOY" "$S2" trigger_deploy '{"serviceId":"srv-sim-prod-api"}' | jq -R .)"

step "Bad tokens are rejected before MCP (negative cases)"
show "curl -s -D - $RGW -H 'Authorization: Bearer garbage' ..."
hdrs=$(curl -s -D - -o /dev/null "$RGW" "${H[@]}" -H 'Authorization: Bearer garbage' -d "$INIT")
expect_contains "garbage token: 401" "401 Unauthorized" "$hdrs"
# Header names are case-insensitive (Go writes "Www-Authenticate").
expect_contains "with an RFC 6750 challenge" 'www-authenticate: bearer realm="writ:render", error="invalid_token"' "$(printf '%s' "$hdrs" | tr '[:upper:]' '[:lower:]')"
TAMPERED="$(printf '%s' "$READ" | cut -d. -f1).$(printf '{"sub":"admin","aud":["writ:render"],"iss":"writ:render","exp":9999999999,"jti":"x","scope":"*"}' | base64 | tr '/+' '_-' | tr -d '=\n').$(printf '%s' "$READ" | cut -d. -f3)"
code=$(curl -s -o /dev/null -w '%{http_code}' "$RGW" "${H[@]}" -H "Authorization: Bearer $TAMPERED" -d "$INIT")
expect_eq "tampered claims (scope *): 401" 401 "$code"
OTHER=$(./bin/writ token issue -url http://localhost:9790 -agent deploy-bot -scope '*' -q)
code=$(curl -s -o /dev/null -w '%{http_code}' "$RGW" "${H[@]}" -H "Authorization: Bearer $OTHER" -d "$INIT")
expect_eq "a token from the generic gateway (aud writ:fake): 401" 401 "$code"

step "Sessions are bound to their identity (negative cases)"
OTHERBOT=$(./bin/writ token issue -agent other-bot -scope render:read -q)
code=$(curl -s -o "$TMP/body" -w '%{http_code}' "$RGW" "${H[@]}" -H "Authorization: Bearer $OTHERBOT" -H "Mcp-Session-Id: $S" -d '{"jsonrpc":"2.0","id":3,"method":"tools/list"}')
expect_eq "another agent's token on deploy-bot's session: 403" 403 "$code"
expect_contains "session user mismatch" "session user mismatch" "$(cat "$TMP/body")"
code=$(curl -s -o /dev/null -w '%{http_code}' "$RGW" "${H[@]}" -H "Mcp-Session-Id: $S" -d '{"jsonrpc":"2.0","id":4,"method":"tools/list"}')
expect_eq "no token on deploy-bot's session: 403" 403 "$code"

step "Revoking a token takes effect immediately"
out=$(run "./bin/writ token list")
printf '%s\n' "$out" | sed 's/^/     /'
expect_contains "the read token is listed for alice" "deploy-bot  alice  render:read" "$out"
READ_ID=$(claims "$READ" | jq -r .jti)
run "./bin/writ token revoke $READ_ID" | sed 's/^/     /'
code=$(curl -s -o /dev/null -w '%{http_code}' "$RGW" "${H[@]}" -H "Authorization: Bearer $READ" -d "$INIT")
expect_eq "revoked token: 401" 401 "$code"
expect_contains "listed as revoked" "revoked" "$(./bin/writ token list -all | grep "$READ_ID")"

step "The audit log names the agent and the person it acted for"
events=$(run "curl -s '$WRIT_ADMIN_URL/audit/events?limit=4'")
expect_contains "agent recorded" '"agent":"deploy-bot"' "$events"
expect_contains "principal recorded" '"onBehalfOf":"alice"' "$events"
expect_contains "token ID recorded" '"tokenId":"tok_' "$events"
out=$(run "./bin/writ audit tail -url $WRIT_ADMIN_URL -n 4")
printf '%s\n' "$out" | sed 's/^/     /' | cut -c1-150
expect_contains "WHO column shows the delegation" "deploy-bot for alice" "$out"

step "A missing allow_anonymous setting denies anonymous calls (fail closed)"
cp -R policies "$TMP/no-anon"
jq 'del(.allow_anonymous)' "$DATA" >"$TMP/no-anon/writ/data.json"
show "./bin/writ policy eval -dir <copy without allow_anonymous> -upstream render -tool list_services -class read"
out=$(./bin/writ policy eval -dir "$TMP/no-anon" -upstream render -tool list_services -class read)
expect_eq "anonymous read denied" false "$(printf '%s' "$out" | jq .allow)"

step "Require identity: switch off anonymous access in the policy (no restart)"
ANON=$(session "")
expect_eq "anonymous call allowed before the change" ok "$(decide "" "$ANON" list_services '{}')"
show "jq '.allow_anonymous = false' $DATA"
jq '.allow_anonymous = false' "$TMP/data.json" >"$DATA"
out=ok
for _ in $(seq 1 40); do
	out=$(decide "" "$ANON" list_services '{}')
	[ "$out" != ok ] && break
	sleep 0.25
done
printf '     %s\n' "$out"
expect_eq "anonymous call now denied" "writ: denied by policy: this gateway requires a Writ agent token; anonymous calls are not allowed" "$out"
expect_eq "token call still allowed" ok "$(decide "$DEPLOY" "$S2" list_services '{}')"
cp "$TMP/data.json" "$DATA"
for _ in $(seq 1 40); do
	[ "$(decide "" "$ANON" list_services '{}')" = ok ] && break
	sleep 0.25
done
expect_eq "anonymous allowed again after restoring" ok "$(decide "" "$ANON" list_services '{}')"
expect_eq "policies/ back to its committed state" "" "$(git status --porcelain -- policies/)"

if [ "${KEEP_RUNNING:-0}" = 1 ]; then
	step "Leave the servers running"
	note "KEEP_RUNNING=1; stop them with: make stop"
else
	step "make stop removes the servers (keys and tokens are kept)"
	run "make stop" >/dev/null
	expect_eq "Render admin API is down (000)" 000 "$(curl -s -o /dev/null -w '%{http_code}' "$WRIT_ADMIN_URL/healthz")"
fi

summary
