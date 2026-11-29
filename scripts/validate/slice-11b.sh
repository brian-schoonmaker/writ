#!/usr/bin/env bash
# Slice 11b: approvals on Kubernetes. Gateways store calls that need
# approval as AccessRequests; one approvals site (its own Deployment) serves
# every gateway replica; the API server enforces who may decide.
# Human-readable version: docs/slices/11b-kubernetes-approvals.md
#
#   make validate SLICE=11b
#
# Env: SKIP_GO_TEST=1 skips `go test` (CI runs it separately).
#      SKIP_K8S=1     skips this slice (CI's Docker job; the kind job runs it).
#      KEEP_RUNNING=1 leaves the kind cluster up at the end.

. "$(dirname "$0")/lib.sh"

printf '%sSlice 11b validation%s\n' "$B" "$RST"
if [ "${SKIP_K8S:-0}" = 1 ]; then
	note "skipped (SKIP_K8S=1); CI runs this slice in its kind job"
	exit 0
fi
require go docker curl jq kind kubectl

KCFG=.writ/kubeconfig
k() { kubectl --kubeconfig "$KCFG" "$@"; }
SITE=http://localhost:8795
IDP=http://localhost:8796
INBOX=http://localhost:8797
GWSA=system:serviceaccount:writ-demo:writ-gw-render
SITESA=system:serviceaccount:writ-system:writ-approvals
TMP=$(mktemp -d)
cleanup() {
	jobs -p | xargs kill 2>/dev/null
	if [ -f "$KCFG" ]; then
		k apply -f deploy/k8s/demo/writpolicy.yaml >/dev/null 2>&1
		k apply -f deploy/k8s/demo/mcpupstream-render.yaml >/dev/null 2>&1
	fi
	rm -rf "$TMP"
}
trap cleanup EXIT

for port in 8794 8795 8796 8797; do
	if curl -s -o /dev/null "http://localhost:$port/"; then
		printf '%sport %s is in use (Docker servers running? make stop)%s\n' "$RED" "$port" "$RST"
		exit 2
	fi
done

forward() {
	jobs -p | xargs kill 2>/dev/null
	k -n writ-system port-forward svc/writ-approvals 8795:8795 >/dev/null 2>&1 &
	k -n writ-demo port-forward svc/writ-idp 8796:8796 >/dev/null 2>&1 &
	k -n writ-demo port-forward svc/writ-inbox 8797:8797 >/dev/null 2>&1 &
	for _ in $(seq 1 40); do
		curl -s -o /dev/null "$SITE/healthz" && curl -s -o /dev/null "$INBOX/messages" && curl -s -o /dev/null "$IDP/jwks" && return
		sleep 0.25
	done
}

# Browser helpers, as in slice 11: cookies in $TMP/USER.jar, page in $TMP/USER.html.
signin() {
	local jar="$TMP/$1.jar" login auth link
	login=$(curl -s -c "$jar" -b "$jar" -o /dev/null -w '%{redirect_url}' "$SITE$2")
	auth=$(curl -s -c "$jar" -b "$jar" -o /dev/null -w '%{redirect_url}' "$login")
	link=$(curl -s -c "$jar" -b "$jar" "$auth" | grep -o "href=\"/authorize/as?[^\"]*user=$(jq -rn --arg u "$1" '$u|@uri')\"" | sed -e 's/^href="//' -e 's/"$//' -e 's/&amp;/\&/g')
	curl -s -L -c "$jar" -b "$jar" -o "$TMP/$1.html" -w '%{url_effective}' "$IDP$link"
}
page() { curl -s -c "$TMP/$1.jar" -b "$TMP/$1.jar" -o "$TMP/$1.html" -w '%{http_code}' "$SITE$2"; }
csrf() { grep -o 'name="csrf" value="[^"]*"' "$TMP/$1.html" | head -n 1 | sed -e 's/.*value="//' -e 's/"$//'; }
decide() {
	curl -s -L -c "$TMP/$1.jar" -b "$TMP/$1.jar" -o "$TMP/$1.html" -w '%{http_code}' \
		--data-urlencode "csrf=$(csrf "$1")" -d "action=$3" --data-urlencode "comment=${4:-}" "$SITE/r/$2"
}
inbox() { curl -s "$INBOX/messages" | jq -r --arg id "$1" '[.messages[].text | select(contains($id))] | join("\n---\n")'; }

# run_job: (re)start the deploy-prod Job (deploy-agent asks to deploy production).
run_job() {
	k -n writ-demo delete job deploy-prod --ignore-not-found --wait=true >/dev/null
	k apply -f deploy/k8s/demo/deploy-job.yaml >/dev/null
}

# pending_ar: wait (up to 30s) for a Pending AccessRequest; print its name.
pending_ar() {
	for _ in $(seq 1 120); do
		id=$(k -n writ-demo get accessrequests -o json | jq -r '[.items[] | select(.status.phase == "Pending")][0].metadata.name // empty')
		[ -n "$id" ] && { printf '%s' "$id"; return; }
		sleep 0.25
	done
}

phase() { k -n writ-demo get accessrequest "$1" -o jsonpath='{.status.phase}'; }

job_done() { # wait for the Job to finish either way; print its log
	for _ in $(seq 1 120); do
		[ -n "$(k -n writ-demo get job deploy-prod -o jsonpath='{.status.succeeded}{.status.failed}')" ] && break
		sleep 0.5
	done
	k -n writ-demo logs job/deploy-prod 2>&1
}

step "Unit tests pass (AccessRequest queue and store, site, controller, CRDs)"
if [ "${SKIP_GO_TEST:-0}" = 1 ]; then
	note "skipped (SKIP_GO_TEST=1)"
else
	expect_ok "go test -race (k8sapprove, approval, approvalweb, controller, api)" "go test -race ./internal/k8sapprove/... ./internal/approval/... ./internal/approvalweb/... ./internal/controller/... ./api/..."
fi

step "Binaries build; make kind-up deploys the approvals site"
expect_ok "go build" "go build -o bin/ ./cmd/..."
out=$(run "make kind-up")
expect_contains "approvals site rolled out" 'deployment "writ-approvals" successfully rolled out' "$out"
expect_eq "AccessRequest CRD installed" accessrequests.writ.dev "$(k get crd accessrequests.writ.dev -o name 2>/dev/null | sed 's|.*/||')"
expect_eq "admission policy installed and bound" "writ-accessrequests writ-accessrequests" \
	"$(k get validatingadmissionpolicy writ-accessrequests -o name | sed 's|.*/||') $(k get validatingadmissionpolicybinding writ-accessrequests -o name | sed 's|.*/||')"
expect_contains "gateway stores approvals as AccessRequests" "approval requests stored as AccessRequests" "$(k -n writ-demo logs deploy/writ-gw-render 2>&1)"

step "Least privilege (kubectl auth can-i)"
can() { k auth can-i "$@" 2>/dev/null; }
expect_eq "gateway: create AccessRequests in its namespace" yes "$(can create accessrequests.writ.dev --as "$GWSA" -n writ-demo)"
expect_eq "gateway: not in other namespaces" no "$(can create accessrequests.writ.dev --as "$GWSA" -n default)"
expect_eq "gateway: can't delete them" no "$(can delete accessrequests.writ.dev --as "$GWSA" -n writ-demo)"
expect_eq "gateway: still no Secrets" no "$(can get secrets --as "$GWSA" -n writ-demo)"
expect_eq "site: list AccessRequests in every namespace" yes "$(can list accessrequests.writ.dev --as "$SITESA" -A)"
expect_eq "site: can't create them" no "$(can create accessrequests.writ.dev --as "$SITESA" -n writ-demo)"
expect_eq "site: can't edit the request" no "$(can update accessrequests.writ.dev --as "$SITESA" -n writ-demo)"
expect_eq "site: no Secrets" no "$(can get secrets --as "$SITESA" -n writ-system)"

step "Require approval for production, run two gateway replicas"
show "kubectl patch writpolicy default: render.protectedAction=approve; kubectl patch mcpupstream render: replicas=2"
k patch writpolicy default --type merge -p '{"spec":{"upstreams":{"render":{"protectedAction":"approve","approvalTimeoutSeconds":300}}}}' >/dev/null
k -n writ-demo patch mcpupstream render --type merge -p '{"spec":{"replicas":2}}' >/dev/null
k -n writ-demo rollout status deploy/writ-gw-render --timeout=120s >/dev/null
for _ in $(seq 1 120); do
	[ "$(k -n writ-demo get pods -l app.kubernetes.io/instance=render --no-headers 2>/dev/null | grep -c Running)" = 2 ] &&
		[ "$(k -n writ-demo get pods -l app.kubernetes.io/instance=render --no-headers 2>/dev/null | wc -l | tr -d ' ')" = 2 ] && break
	sleep 0.5
done
expect_eq "two gateway pods" 2 "$(k -n writ-demo get pods -l app.kubernetes.io/instance=render --no-headers | grep -c Running)"
sleep 6 # gateways and the site poll the policy bundle every few seconds
forward

step "A secretless agent's production deploy waits as an AccessRequest"
show "kubectl apply -f deploy/k8s/demo/deploy-job.yaml   # deploy-agent: trigger_deploy srv-sim-prod-api"
run_job
ID=$(pending_ar)
expect_eq "an AccessRequest is Pending" Pending "$( [ -n "$ID" ] && phase "$ID")"
k -n writ-demo get accessrequests | sed 's/^/     /'
ar=$(k -n writ-demo get accessrequest "$ID" -o json)
expect_eq "it records tool, agent, and target" "trigger_deploy deploy-agent@writ-demo yes" \
	"$(printf '%s' "$ar" | jq -r '"\(.spec.tool) \(.spec.agent) \(if (.spec.args | contains("srv-sim-prod-api")) then "yes" else "no" end)"')"
holder=$(k -n writ-demo logs -l app.kubernetes.io/instance=render --prefix --tail=200 | grep "awaiting approval" | grep "$ID" | sed -E 's|^\[pod/([^/]+)/.*|\1|')
note "held by gateway pod ${holder:-?}; the site runs separately in writ-system"
sleep 3
expect_contains "the site's notifier posts the link" "<$SITE/r/$ID|Review request $ID>" "$(inbox "$ID")"

step "Nobody can approve with kubectl: the API server refuses (negative cases)"
out=$(k -n writ-demo patch accessrequest "$ID" --subresource=status --type merge -p '{"status":{"phase":"Approved","approver":"admin"}}' 2>&1)
printf '     %s\n' "$out" | cut -c1-170
expect_contains "cluster admin can't approve" "only the Writ approvals site can approve or deny" "$out"
out=$(k -n writ-demo patch accessrequest "$ID" --as "$GWSA" --subresource=status --type merge -p '{"status":{"phase":"Approved","approver":"gw"}}' 2>&1)
expect_contains "the gateway itself can't approve" "only the Writ approvals site can approve or deny" "$out"
out=$(k -n writ-demo patch accessrequest "$ID" --type merge -p '{"spec":{"tool":"list_services"}}' 2>&1)
expect_contains "the request can't be edited" "an AccessRequest's request is immutable" "$out"
out=$(printf '%s' "$ar" | jq '.metadata = {name: "apr-forged"} | del(.status)' | k -n writ-demo create -f - 2>&1)
expect_contains "nobody but a gateway can create one" "only Writ gateways create AccessRequests" "$out"
expect_eq "still Pending" Pending "$(phase "$ID")"

step "On the site: mallory can't, bob approves; the agent's call proceeds"
signin mallory@example.net "/r/$ID" >/dev/null
expect_contains "mallory isn't an approver (WritPolicy approvers)" "mallory@example.net is not an approver" "$(cat "$TMP/mallory@example.net.html")"
expect_eq "mallory's forged approve is refused (403)" 403 "$(decide mallory@example.net "$ID" approve)"
landed=$(signin bob@example.com "/r/$ID")
expect_eq "SSO brings bob to the shared link" "$SITE/r/$ID" "$landed"
expect_contains "page shows the namespace" "writ-demo" "$(cat "$TMP/bob@example.com.html")"
expect_eq "bob approves" 200 "$(decide bob@example.com "$ID" approve 'release v2, checked')"
log=$(job_done)
printf '     agent: %s\n' "$(printf '%s' "$log" | grep -o '\\"status\\":\\"[a-z]*\\"' | head -n 1)"
expect_contains "the agent's deploy was created" '\"status\":\"created\"' "$log"
expect_eq "AccessRequest: Approved by bob, via sso" "Approved bob@example.com sso" \
	"$(k -n writ-demo get accessrequest "$ID" -o jsonpath='{.status.phase} {.status.approver} {.status.via}')"
expect_contains "the holding gateway logged bob's approval" "approver=bob@example.com" \
	"$(k -n writ-demo logs -l app.kubernetes.io/instance=render --prefix --tail=200 | grep "msg=approved" | grep "$ID")"
sleep 3
expect_contains "the webhook hears the decision" "*Approved* by bob@example.com" "$(inbox "$ID")"

step "Decisions are final"
expect_eq "deciding again on the site: 409" 409 "$(page bob@example.com "/r/$ID" >/dev/null; decide bob@example.com "$ID" deny)"
out=$(k -n writ-demo patch accessrequest "$ID" --as "$SITESA" --subresource=status --type merge -p '{"status":{"phase":"Denied"}}' 2>&1)
expect_contains "even the site's identity can't change it" "an AccessRequest's decision is final" "$out"

step "bob denies the next one; the agent sees why"
run_job
DENY_ID=$(pending_ar)
page bob@example.com "/r/$DENY_ID" >/dev/null
expect_eq "bob denies" 200 "$(decide bob@example.com "$DENY_ID" deny 'change freeze')"
expect_contains "agent sees the denial and reason" "denied by bob@example.com: change freeze" "$(job_done)"
expect_eq "AccessRequest: Denied" Denied "$(phase "$DENY_ID")"

step "A gateway restart doesn't leave approvable orphans; records survive"
run_job
ORPHAN=$(pending_ar)
show "kubectl rollout restart deploy/writ-gw-render   # while $ORPHAN waits"
k -n writ-demo rollout restart deploy/writ-gw-render >/dev/null
k -n writ-demo rollout status deploy/writ-gw-render --timeout=120s >/dev/null
for _ in $(seq 1 40); do [ "$(phase "$ORPHAN")" != Pending ] && break; sleep 0.5; done
expect_eq "the waiting call was canceled when its gateway stopped" Canceled "$(phase "$ORPHAN")"
page bob@example.com "/r/$ORPHAN" >/dev/null
expect_eq "the site offers no buttons for it" 0 "$(grep -c 'value="approve"' "$TMP/bob@example.com.html")"
page bob@example.com "/" >/dev/null
expect_contains "earlier decisions are still listed on the site" "$ID" "$(cat "$TMP/bob@example.com.html")"
expect_eq "and in the cluster" "Approved Denied" "$(phase "$ID") $(phase "$DENY_ID")"

step "Restore the demo policy and gateway"
run "k apply -f deploy/k8s/demo/writpolicy.yaml" | sed 's/^/     /'
run "k apply -f deploy/k8s/demo/mcpupstream-render.yaml" | sed 's/^/     /'
k -n writ-demo delete job deploy-prod --ignore-not-found >/dev/null

if [ "${KEEP_RUNNING:-0}" = 1 ]; then
	step "Leave the cluster running"
	note "KEEP_RUNNING=1; delete it with: make kind-down"
else
	step "make kind-down deletes the cluster"
	jobs -p | xargs kill 2>/dev/null
	run "make kind-down" >/dev/null
	expect_eq "cluster gone" "" "$(kind get clusters 2>/dev/null | grep -x writ)"
	rm -f "$KCFG"
fi

summary
