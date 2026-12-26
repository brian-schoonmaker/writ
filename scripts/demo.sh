#!/usr/bin/env bash
# The Writ demo: one scripted walkthrough of what Writ does, against the
# offline Docker servers.
#
#   make demo                 # pauses between acts (press Enter)
#   DEMO_PAUSE=0 make demo    # runs straight through
#
# Temporarily switches Render's protected environments to "approve" in
# policies/writ/data.json and restores it on exit.
set -u
cd "$(dirname "$0")/.."

GW=http://localhost:8791/mcp
ADMIN=http://localhost:9791
SITE=http://localhost:8795
IDP=http://localhost:8796
INBOX=http://localhost:8797
SIM=http://localhost:8091
DATA=policies/writ/data.json
TMP=$(mktemp -d)
PAUSE=${DEMO_PAUSE:-1}
[ -t 0 ] || PAUSE=0

if [ -t 1 ]; then B=$'\e[1m' D=$'\e[2m' C=$'\e[36m' G=$'\e[32m' R=$'\e[0m'; else B= D= C= G= R=; fi

cleanup() {
	jobs -p | xargs kill 2>/dev/null
	[ -f "$TMP/data.json" ] && cp "$TMP/data.json" "$DATA"
	rm -rf "$TMP"
}
trap cleanup EXIT

act() {
	if [ "$PAUSE" = 1 ]; then printf '\n%s[Enter for the next act]%s' "$D" "$R"; read -r _; fi
	printf '\n%s━━ %s ━━%s\n' "$B" "$*" "$R"
}
say() { printf '%s%s%s\n' "$C" "$*" "$R"; }
cmd() { printf '%s$ %s%s\n' "$D" "$*" "$R"; }
out() { sed 's/^/   /'; }

# call TOKEN TOOL ARGS: print the tool's result or Writ's refusal, briefly.
call() {
	./bin/mcpprobe -timeout 120s -url "$GW" -token "$1" call "$2" "$3" 2>/dev/null |
		jq -r '.[0].text | (fromjson? | if type == "array" then "→ \(length) services" else "→ \(.status // "ok") \(.id // "")" end) // .' | cut -c1-160
}

signin() { # signin USER PATH: sign in through the dev IdP like a browser
	local jar="$TMP/$1.jar" login auth link
	login=$(curl -s -c "$jar" -b "$jar" -o /dev/null -w '%{redirect_url}' "$SITE$2")
	auth=$(curl -s -c "$jar" -b "$jar" -o /dev/null -w '%{redirect_url}' "$login")
	link=$(curl -s -c "$jar" -b "$jar" "$auth" | grep -o "href=\"/authorize/as?[^\"]*user=$(jq -rn --arg u "$1" '$u|@uri')\"" | sed -e 's/^href="//' -e 's/"$//' -e 's/&amp;/\&/g')
	curl -s -L -c "$jar" -b "$jar" -o "$TMP/$1.html" "$IDP$link"
}

if [ -n "$(git status --porcelain -- policies/)" ]; then
	echo "policies/ has uncommitted changes; commit or stash them first." >&2
	exit 2
fi
cp "$DATA" "$TMP/data.json"

printf '%sWrit: scoped, short-lived, audited access for AI agents to MCP servers%s\n' "$B" "$R"
say "Everything runs locally: a simulated Render MCP server, Writ in front of it,"
say "a dev SSO provider, and a Slack stand-in. No accounts, no cloud costs."
cmd "make start"
make start >/dev/null || exit 1
echo "   servers are up"

act "Act 1: agents get scoped identities, not your API key"
say "The gateway holds the Render key. Agents get short-lived Writ tokens instead,"
say "naming who they act for and how far they may go."
cmd "writ token issue -agent deploy-bot -for alice -task 'ship v2' -scope render:destructive"
DEPLOY=$(./bin/writ token issue -url "$ADMIN" -agent deploy-bot -for alice -task 'ship v2' -scope render:destructive -q)
cmd "writ token issue -agent docs-bot -scope render:read"
READER=$(./bin/writ token issue -url "$ADMIN" -agent docs-bot -scope render:read -q)
./bin/writ token list -url "$ADMIN" | grep -E 'AGENT|deploy-bot|docs-bot' | tail -3 | out

act "Act 2: policy decides every call"
say "docs-bot (render:read) lists services, but can't deploy:"
call "$READER" list_services '{}' | out
call "$READER" trigger_deploy '{"serviceId":"srv-sim-staging-api"}' | out
say "deploy-bot can deploy staging..."
call "$DEPLOY" trigger_deploy '{"serviceId":"srv-sim-staging-api"}' | out
say "...but production is a protected environment (like Render's own):"
call "$DEPLOY" trigger_deploy '{"serviceId":"srv-sim-prod-api"}' | out

act "Act 3: or asks a human, who signs in with SSO"
say "Change one line of policy: production deploys need approval. No restart."
cmd "jq '.upstreams.render.protected_action = \"approve\"' $DATA"
jq '.upstreams.render.protected_action = "approve" | .upstreams.render.approval_timeout_seconds = 300' "$TMP/data.json" >"$DATA"
sleep 6
say "deploy-bot asks again. The call waits, and the approvers get a message:"
call "$DEPLOY" trigger_deploy '{"serviceId":"srv-sim-prod-api"}' >"$TMP/deploy.out" &
CALL=$!
for _ in $(seq 1 40); do ID=$(./bin/writ approvals -url "$ADMIN" -json 2>/dev/null | jq -r '.[0].id // empty'); [ -n "$ID" ] && break; sleep 0.25; done
sleep 1
curl -s "$INBOX/messages" | jq -r --arg id "$ID" '[.messages[].text | select(contains($id))][0]' | out
if [ "$PAUSE" = 1 ]; then
	say "Open $INBOX, click the link, sign in as bob@example.com, and click Approve."
	say "(Try mallory@example.net first: not an approver. alice@example.com: it's her own request.)"
	wait "$CALL"
else
	say "bob@example.com opens the link, signs in, and approves:"
	signin bob@example.com "/r/$ID"
	csrf=$(grep -o 'name="csrf" value="[^"]*"' "$TMP/bob@example.com.html" | head -n 1 | sed -e 's/.*value="//' -e 's/"$//')
	curl -s -L -o /dev/null -c "$TMP/bob@example.com.jar" -b "$TMP/bob@example.com.jar" -H "Origin: $SITE" --data-urlencode "csrf=$csrf" -d action=approve --data-urlencode "comment=release v2, checked" "$SITE/r/$ID"
	wait "$CALL"
fi
say "The agent's call went through:"
out <"$TMP/deploy.out"
cp "$TMP/data.json" "$DATA"

act "Act 4: everything is audited"
cmd "writ audit tail -n 5"
./bin/writ audit tail -url "$ADMIN" -n 5 | cut -c1-150 | out

act "Act 5: least privilege, from evidence"
say "greedy-bot was given destructive access and only ever reads:"
GREEDY=$(./bin/writ token issue -url "$ADMIN" -agent greedy-bot -scope render:destructive -q)
call "$GREEDY" list_services '{}' >/dev/null
cmd "writ report"
./bin/writ report -url "$ADMIN" | grep -E '^AGENT|^greedy-bot' | out
./bin/writ report -url "$ADMIN" -json | jq -r '.agents[] | select(.agent == "greedy-bot") | .suggestions[0] | "\(.summary)\n$ \(.command)"' | out

act "Act 6: the gateway's own credential can be short-lived too"
say "A token service mints upstream keys that live 15 seconds; Writ rotates them"
say "without agents noticing (see slice 13). A stolen key simply stops working:"
KEY=$(curl -s -u writ-gateway:sts_dev_secret_not_a_secret -d grant_type=client_credentials "$SIM/oauth/token" | jq -r .access_token)
probe() { curl -s -o /dev/null -w '%{http_code}' "$SIM/mcp" -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"demo","version":"0"}}}'; }
printf '   key works now: %s\n' "$(probe)"
sleep 16
printf '   16 seconds later: %s\n' "$(probe)"

act "Act 7: one page for the team"
say "Approvers see it all on the dashboard (signed in with SSO): $SITE/dashboard"
# bob may already be signed in from act 3; sign in only if sent to SSO.
code=$(curl -s -c "$TMP/bob@example.com.jar" -b "$TMP/bob@example.com.jar" -o "$TMP/bob@example.com.html" -w '%{http_code}' "$SITE/dashboard")
[ "$code" = 200 ] || signin bob@example.com /dashboard
grep -o 'Calls, last 24h</div><div class="figure">[0-9]*' "$TMP/bob@example.com.html" | sed 's/<[^>]*>/ /g; s/  */ /g' | out

printf '\n%s%sThat was Writ.%s Stop the servers with: make stop\n' "$B" "$G" "$R"
