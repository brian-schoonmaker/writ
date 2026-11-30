#!/usr/bin/env bash
# Slice 11: the approver experience. Approvers sign in with SSO (OIDC) to the
# approvals site, open a request from a shared link (posted to a
# Slack-compatible webhook), and approve or deny it; policy decides who may.
# Human-readable version: docs/slices/11-approver-experience.md
#
#   make validate SLICE=11
#
# Uses the offline dev IdP (writ-dev idp) and webhook inbox (writ-dev inbox).
# Switches Render's protected environments to "approve" by editing
# policies/writ/data.json, and restores it on exit.
#
# Env: SKIP_GO_TEST=1 skips `go test` (CI runs it separately).
#      KEEP_RUNNING=1 leaves the servers running at the end.

. "$(dirname "$0")/lib.sh"

DATA=policies/writ/data.json
GW=http://localhost:8791/mcp
ADMIN=http://localhost:9791
SITE=http://localhost:8795
IDP=http://localhost:8796
INBOX=http://localhost:8797
TMP=$(mktemp -d)
cleanup() {
	jobs -p | xargs kill 2>/dev/null
	[ -f "$TMP/data.json" ] && cp "$TMP/data.json" "$DATA"
	rm -rf "$TMP"
}
trap cleanup EXIT

printf '%sSlice 11 validation%s\n' "$B" "$RST"
require go docker curl jq

if [ -n "$(git status --porcelain -- policies/)" ]; then
	printf '%spolicies/ has uncommitted changes; commit or stash them first:%s\n' "$RED" "$RST"
	git status --short -- policies/
	exit 2
fi
cp "$DATA" "$TMP/data.json"

# signin USER PATH: sign USER in through the dev IdP, starting at PATH on the
# approvals site, the way a browser would; cookies go to $TMP/USER.jar and
# the page you land on to $TMP/USER.html. Prints where you landed.
signin() {
	local jar="$TMP/$1.jar" auth link
	auth=$(curl -s -c "$jar" -b "$jar" -o /dev/null -w '%{redirect_url}' "$SITE/login?next=$(jq -rn --arg p "$2" '$p|@uri')")
	link=$(curl -s -c "$jar" -b "$jar" "$auth" | grep -o "href=\"/authorize/as?[^\"]*user=$(jq -rn --arg u "$1" '$u|@uri')\"" | sed -e 's/^href="//' -e 's/"$//' -e 's/&amp;/\&/g')
	curl -s -L -c "$jar" -b "$jar" -o "$TMP/$1.html" -w '%{url_effective}' "$IDP$link"
}

# page USER PATH: fetch PATH as USER into $TMP/USER.html.
page() { curl -s -c "$TMP/$1.jar" -b "$TMP/$1.jar" -o "$TMP/$1.html" -w '%{http_code}' "$SITE$2"; }

csrf() { grep -o 'name="csrf" value="[^"]*"' "$TMP/$1.html" | head -n 1 | sed -e 's/.*value="//' -e 's/"$//'; }

# decide USER ID ACTION [COMMENT]: submit the request page's form as USER.
# Prints the HTTP status of the final page.
decide() {
	curl -s -L -c "$TMP/$1.jar" -b "$TMP/$1.jar" -o "$TMP/$1.html" -w '%{http_code}' \
		-H "Origin: $SITE" --data-urlencode "csrf=$(csrf "$1")" -d "action=$3" --data-urlencode "comment=${4:-}" "$SITE/r/$2"
}

# deploy SERVICE: call trigger_deploy as deploy-bot acting for alice; prints
# "created" or the denial.
deploy() {
	./bin/mcpprobe -timeout 90s -url "$GW" -token "$TOKEN" call trigger_deploy '{"serviceId":"'"$1"'"}' 2>&1 |
		jq -r '.[0].text | (fromjson? | .status) // .' 2>/dev/null
}

# pending_id: wait (up to 5s) for a pending approval and print its ID.
pending_id() {
	for _ in $(seq 1 50); do
		id=$(./bin/writ approvals -url "$ADMIN" -json 2>/dev/null | jq -r '.[0].id // empty')
		[ -n "$id" ] && { printf '%s' "$id"; return; }
		sleep 0.1
	done
}

# inbox ID: the webhook messages that mention approval ID, oldest first.
inbox() { curl -s "$INBOX/messages" | jq -r --arg id "$1" '[.messages[].text | select(contains($id))] | join("\n---\n")'; }

step "Unit tests pass (approvals site, OIDC, notifications, approver policy)"
if [ "${SKIP_GO_TEST:-0}" = 1 ]; then
	note "skipped (SKIP_GO_TEST=1)"
else
	expect_ok "go test -race (approvalweb, oidc, devidp, notify, approval, policy)" "go test -race ./internal/approvalweb/... ./internal/oidc/... ./internal/devidp/... ./internal/notify/... ./internal/approval/... ./internal/policy/..."
fi
out=$(go run ./cmd/writ policy test 2>&1)
expect_contains "approver Rego tests pass" "PASS  data.writ.approvals_test.test_two_person_rule_by_name" "$out"

step "Binaries build; make start brings up the approvals site, dev IdP, and inbox"
expect_ok "go build" "go build -o bin/ ./cmd/..."
out=$(run "make start")
expect_contains "approvals site answers" "waiting for $SITE/healthz ok" "$out"
expect_contains "dev IdP answers" "waiting for $IDP/.well-known/openid-configuration ok" "$out"
expect_eq "IdP requires PKCE (S256)" S256 "$(curl -s "$IDP/.well-known/openid-configuration" | jq -r '.code_challenge_methods_supported[0]')"

step "Signed out, the site sends you to SSO"
out=$(curl -s -o /dev/null -w '%{http_code} %{redirect_url}' "$SITE/")
printf '     GET / -> %s\n' "$out"
expect_eq "GET / redirects to sign-in" "302 $SITE/login?next=%2F" "$out"
auth=$(curl -s -o /dev/null -w '%{redirect_url}' "$SITE/login")
expect_contains "sign-in goes to the IdP with PKCE" "$IDP/authorize?" "$auth"
expect_contains "and code_challenge_method=S256" "code_challenge_method=S256" "$auth"
headers=$(curl -s -D - -o /dev/null "$SITE/healthz")
expect_contains "pages can't be framed" "X-Frame-Options: DENY" "$headers"
expect_contains "and send no Referer to other sites" "Referrer-Policy: same-origin" "$headers"

step "Switch Render's protected environments to require approval (no restart)"
show "jq '.upstreams.render.protected_action = \"approve\" | .upstreams.render.approval_timeout_seconds = 60' $DATA"
jq '.upstreams.render.protected_action = "approve" | .upstreams.render.approval_timeout_seconds = 60' "$TMP/data.json" >"$DATA"
show "./bin/writ token issue -url $ADMIN -agent deploy-bot -for alice -task 'ship v2' -scope render:destructive"
TOKEN=$(./bin/writ token issue -url "$ADMIN" -agent deploy-bot -for alice -task 'ship v2' -scope render:destructive -q)
for _ in $(seq 1 40); do
	deploy srv-sim-prod-api >/dev/null &
	probe=$!
	id=$(pending_id)
	if [ -n "$id" ]; then
		./bin/writ deny "$id" -url "$ADMIN" -as validate -comment probe >/dev/null
		wait "$probe"
		break
	fi
	wait "$probe"
	sleep 0.25
done
expect_eq "policy now asks for approval" yes "$([ -n "${id:-}" ] && echo yes || echo no)"

step "An agent's production deploy waits; the webhook (Slack stand-in) gets a link"
show "deploy srv-sim-prod-api &   # deploy-bot, acting for alice; waits"
deploy srv-sim-prod-api >"$TMP/approve.out" &
call=$!
ID=$(pending_id)
sleep 1
msg=$(inbox "$ID")
printf '%s\n' "$msg" | sed 's/^/     /' | cut -c1-160
expect_contains "message says who wants what" "*Approval needed:* deploy-bot (for alice) wants to run \`trigger_deploy\` on render" "$msg"
expect_contains "and links to the request" "<$SITE/r/$ID|Review request $ID>" "$msg"

step "mallory (signed in, not an approver) opens the link: no buttons, can't forge it"
landed=$(signin mallory@example.net "/r/$ID")
expect_eq "SSO brings mallory back to the shared link" "$SITE/r/$ID" "$landed"
expect_contains "page explains why" "mallory@example.net is not an approver for &#34;render&#34;" "$(cat "$TMP/mallory@example.net.html")"
expect_eq "no approve button" 0 "$(grep -c 'value="approve"' "$TMP/mallory@example.net.html")"
expect_eq "a forged approve is refused (403)" 403 "$(decide mallory@example.net "$ID" approve)"
expect_eq "a forged deny is refused too (403)" 403 "$(decide mallory@example.net "$ID" deny)"

step "alice (the person the agent acts for) can't approve her own request"
signin alice@example.com "/r/$ID" >/dev/null
expect_contains "two-person rule" "can&#39;t approve a call the agent made on their behalf (two-person rule)" "$(cat "$TMP/alice@example.com.html")"
expect_eq "alice's forged approve is refused (403)" 403 "$(decide alice@example.com "$ID" approve)"
expect_eq "still waiting" pending "$(./bin/writ approvals -url "$ADMIN" -json | jq -r --arg id "$ID" '.[] | select(.id == $id) | .status')"

step "bob signs in from the link and approves; the agent's call proceeds"
landed=$(signin bob@example.com "/r/$ID")
expect_eq "SSO brings bob back to the shared link" "$SITE/r/$ID" "$landed"
expect_contains "page shows the target" "srv-sim-prod-api" "$(cat "$TMP/bob@example.com.html")"
expect_eq "bob sees the approve button" 1 "$(grep -c 'value="approve"' "$TMP/bob@example.com.html")"
show "click Approve (comment: 'release v2, checked')"
expect_eq "approve accepted" 200 "$(decide bob@example.com "$ID" approve 'release v2, checked')"
expect_contains "decided by bob's verified email" "bob@example.com (signed in)" "$(cat "$TMP/bob@example.com.html")"
wait "$call"
printf '     agent saw: %s\n' "$(cat "$TMP/approve.out")"
expect_eq "the deploy was created" created "$(cat "$TMP/approve.out")"
expect_eq "approving again does nothing (409)" 409 "$(page bob@example.com "/r/$ID" >/dev/null; decide bob@example.com "$ID" approve)"
sleep 1
expect_contains "the webhook hears the decision" "*Approved* by bob@example.com" "$(inbox "$ID")"

step "bob denies the next one with a reason; the agent sees it"
deploy srv-sim-prod-api >"$TMP/deny.out" &
call=$!
DENY_ID=$(pending_id)
page bob@example.com "/r/$DENY_ID" >/dev/null
expect_eq "deny accepted" 200 "$(decide bob@example.com "$DENY_ID" deny 'change freeze')"
wait "$call"
printf '     agent saw: %s\n' "$(cat "$TMP/deny.out")"
expect_eq "denial names approver and reason" "writ: denied by policy: approval $DENY_ID denied by bob@example.com: change freeze" "$(cat "$TMP/deny.out")"

step "Forms are protected (negative cases)"
deploy srv-sim-prod-api >/dev/null &
call=$!
CSRF_ID=$(pending_id)
page bob@example.com "/r/$CSRF_ID" >/dev/null
code=$(curl -s -o /dev/null -w '%{http_code}' -b "$TMP/bob@example.com.jar" -d action=approve "$SITE/r/$CSRF_ID")
expect_eq "no CSRF token: 403" 403 "$code"
code=$(curl -s -o /dev/null -w '%{http_code}' -b "$TMP/bob@example.com.jar" -H 'Origin: null' --data-urlencode "csrf=$(csrf bob@example.com)" -d action=approve "$SITE/r/$CSRF_ID")
expect_eq "an opaque origin (Origin: null) is refused (403)" 403 "$code"
code=$(curl -s -o /dev/null -w '%{http_code}' -b "$TMP/bob@example.com.jar" -H 'Origin: https://evil.example' --data-urlencode "csrf=$(csrf bob@example.com)" -d action=approve "$SITE/r/$CSRF_ID")
expect_eq "another site's Origin: 403" 403 "$code"
code=$(curl -s -o /dev/null -w '%{http_code} %{redirect_url}' -d action=approve "$SITE/r/$CSRF_ID")
expect_eq "signed out: sent to sign in" "303 $SITE/login?next=%2Fr%2F$CSRF_ID" "$code"
forged=$(printf '%s' '{"email":"bob@example.com","csrf":"x","exp":9999999999}' | base64 | tr '+/' '-_' | tr -d '=\n').AAAA
code=$(curl -s -o /dev/null -w '%{http_code}' -b "writ_session=$forged" "$SITE/")
expect_eq "forged session cookie: not signed in (302)" 302 "$code"
landed=$(signin bob@example.com "//evil.example/")
expect_eq "login can't bounce you to another site" "$SITE/" "$landed"
expect_eq "the request is still waiting" pending "$(./bin/writ approvals -url "$ADMIN" -json | jq -r --arg id "$CSRF_ID" '.[] | select(.id == $id) | .status')"
./bin/writ deny "$CSRF_ID" -url "$ADMIN" -as validate >/dev/null
wait "$call"

step "The audit log records the approver's SSO identity"
events=$(run "curl -s '$ADMIN/audit/events?tool=trigger_deploy&limit=20'")
row() { printf '%s' "$events" | jq -r --arg id "$1" '.events[] | select(.approvalId == $id) | "\(.outcome) \(.approver // "-") \(.who // .agent // "-")"'; }
expect_contains "approved call: ok, approver bob@example.com" "ok bob@example.com" "$(row "$ID")"
expect_contains "denied call: denied, approver bob@example.com" "denied bob@example.com" "$(row "$DENY_ID")"
expect_eq "the request records how bob was identified" sso "$(curl -s "$ADMIN/approvals/$ID" | jq -r .via)"

step "Sign out"
page bob@example.com / >/dev/null
curl -s -o /dev/null -c "$TMP/bob@example.com.jar" -b "$TMP/bob@example.com.jar" -H "Origin: $SITE" --data-urlencode "csrf=$(csrf bob@example.com)" "$SITE/logout"
expect_eq "bob is signed out (302 to sign-in)" 302 "$(curl -s -o /dev/null -w '%{http_code}' -b "$TMP/bob@example.com.jar" "$SITE/")"

step "Restore the policy"
cp "$TMP/data.json" "$DATA"
expect_eq "policies/ back to its committed state" "" "$(git status --porcelain -- policies/)"

if [ "${KEEP_RUNNING:-0}" = 1 ]; then
	step "Leave the servers running"
	note "KEEP_RUNNING=1; stop them with: make stop"
else
	step "make stop removes the servers"
	run "make stop" >/dev/null
	expect_eq "approvals site is down (000)" 000 "$(curl -s -o /dev/null -w '%{http_code}' "$SITE/healthz")"
fi

summary
