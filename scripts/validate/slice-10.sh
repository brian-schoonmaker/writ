#!/usr/bin/env bash
# Slice 10: secretless workload identity on Kubernetes (RFC 8693 token
# exchange of ServiceAccount tokens for Writ tokens).
# Human-readable version: docs/slices/10-workload-identity.md
#
#   make validate SLICE=10
#
# Env: SKIP_GO_TEST=1 skips `go test` (CI runs it separately).
#      SKIP_K8S=1     skips this slice (CI's Docker job; the kind job runs it).
#      KEEP_RUNNING=1 leaves the kind cluster up at the end.

. "$(dirname "$0")/lib.sh"

printf '%sSlice 10 validation%s\n' "$B" "$RST"
if [ "${SKIP_K8S:-0}" = 1 ]; then
	note "skipped (SKIP_K8S=1); CI runs this slice in its kind job"
	exit 0
fi
require go docker curl jq kind kubectl

KCFG=.writ/kubeconfig
k() { kubectl --kubeconfig "$KCFG" "$@"; }
GW=http://localhost:8794
ADMIN=http://localhost:9794
TMP=$(mktemp -d)
PF_PID=""
cleanup() {
	[ -n "$PF_PID" ] && kill "$PF_PID" 2>/dev/null
	[ -f "$KCFG" ] && k apply -f deploy/k8s/demo/mcpupstream-render.yaml >/dev/null 2>&1
	rm -rf "$TMP"
}
trap cleanup EXIT

forward() {
	[ -n "$PF_PID" ] && kill "$PF_PID" 2>/dev/null
	k -n writ-demo port-forward deploy/writ-gw-render 8794:8080 9794:9090 >/dev/null 2>&1 &
	PF_PID=$!
	for _ in $(seq 1 40); do curl -s -o /dev/null "$ADMIN/healthz" && return; sleep 0.25; done
}

# settled: wait until exactly one gateway pod exists and is ready (no rollout
# in progress), since MCP sessions are pod-local.
settled() {
	k -n writ-demo rollout status deploy/writ-gw-render --timeout=120s >/dev/null
	for _ in $(seq 1 120); do
		[ "$(k -n writ-demo get pods -l app.kubernetes.io/instance=render --no-headers 2>/dev/null | wc -l | tr -d ' ')" = 1 ] && return
		sleep 0.5
	done
}

# exchange SUBJECT_FILE [SCOPE]: POST to /token; prints the JSON response.
exchange() {
	local args=(--data-urlencode "grant_type=urn:ietf:params:oauth:grant-type:token-exchange"
		--data-urlencode "subject_token=$(cat "$1")"
		--data-urlencode "subject_token_type=urn:ietf:params:oauth:token-type:jwt")
	[ -n "${2:-}" ] && args+=(--data-urlencode "scope=$2")
	curl -s "$GW/token" "${args[@]}"
}

satoken() { k -n writ-demo create token "$1" "${@:2}"; }

step "Unit tests pass (token exchange, verifier, controller)"
if [ "${SKIP_GO_TEST:-0}" = 1 ]; then
	note "skipped (SKIP_GO_TEST=1)"
else
	expect_ok "go test -race ./internal/exchange/... ./internal/controller/... ./api/..." "go test -race ./internal/exchange/... ./internal/controller/... ./api/..."
fi

step "Binaries build"
expect_ok "go build" "go build -o bin/ ./cmd/..."

step "make kind-up deploys the gateway with token exchange enabled"
out=$(run "make kind-up")
expect_contains "gateway rolled out" 'deployment "writ-gw-render" successfully rolled out' "$out"
settled
logs=$(k -n writ-demo logs deploy/writ-gw-render 2>&1)
expect_contains "token exchange enabled for 2 grants" 'token exchange enabled" path=/token audience=writ:render grants=2' "$logs"

step "The MCPUpstream's grants reach the gateway; the gateway has its own identity"
grants=$(run "k -n writ-demo get cm writ-gw-render -o jsonpath='{.data.grants\.json}'")
printf '%s' "$grants" | jq -c '.[]' | sed 's/^/     /'
expect_eq "deploy-agent and readonly-agent granted" "deploy-agent:render:destructive readonly-agent:render:read" \
	"$(printf '%s' "$grants" | jq -r '[.[] | "\(.serviceAccount):\(.scopes | join(","))"] | join(" ")')"
expect_eq "gateway runs as ServiceAccount writ-gw-render" writ-gw-render "$(k -n writ-demo get deploy writ-gw-render -o jsonpath='{.spec.template.spec.serviceAccountName}')"
expect_eq "which can't do anything in the cluster (e.g. create pods)" no "$(k auth can-i create pods --as system:serviceaccount:writ-demo:writ-gw-render -n writ-demo 2>/dev/null)"
expect_eq "nor read Secrets" no "$(k auth can-i get secrets --as system:serviceaccount:writ-demo:writ-gw-render -n writ-demo 2>/dev/null)"

step "A secretless agent pod: projected token in, Writ token out"
k -n writ-demo delete job readonly-agent --ignore-not-found >/dev/null
run "k apply -f deploy/k8s/demo/agent-job.yaml" | sed 's/^/     /'
expect_ok "the Job completes" "kubectl --kubeconfig $KCFG -n writ-demo wait --for=condition=complete job/readonly-agent --timeout=90s"
jlog=$(k -n writ-demo logs job/readonly-agent 2>&1)
printf '%s\n' "$jlog" | head -n 1 | sed 's/^/     /'
expect_contains "exchanged for a read-scoped Writ token" 'exchanged subject token for a Writ token (scope "render:read"' "$jlog"
expect_contains "and listed the services" "srv-sim-prod-api" "$jlog"
pod=$(k -n writ-demo get pod -l job-name=readonly-agent -o jsonpath='{.items[0].metadata.name}')
expect_eq "the pod mounts no API-server token" false "$(k -n writ-demo get pod "$pod" -o jsonpath='{.spec.automountServiceAccountToken}')"
expect_eq "its only volume is the writ:render projected token" "writ-token writ:render" \
	"$(k -n writ-demo get pod "$pod" -o jsonpath='{.spec.volumes[*].name} {.spec.volumes[0].projected.sources[0].serviceAccountToken.audience}')"
expect_eq "and it has no Secrets or env vars" "" "$(k -n writ-demo get pod "$pod" -o jsonpath='{.spec.containers[0].env}{.spec.containers[0].envFrom}')"

forward

step "The exchange response follows RFC 8693"
satoken deploy-agent --audience writ:render --duration 10m >"$TMP/deploy.tok"
resp=$(exchange "$TMP/deploy.tok")
printf '     %s\n' "$(printf '%s' "$resp" | jq -c 'del(.access_token)')"
expect_eq "issued_token_type, token_type, scope" "urn:ietf:params:oauth:token-type:jwt Bearer render:destructive" \
	"$(printf '%s' "$resp" | jq -r '"\(.issued_token_type) \(.token_type) \(.scope)"')"
expect_eq "never outlives the 10-minute ServiceAccount token" yes "$(printf '%s' "$resp" | jq -r 'if .expires_in <= 600 and .expires_in > 500 then "yes" else "no" end')"
claims=$(printf '%s' "$resp" | jq -r .access_token | cut -d. -f2 | tr '_-' '/+' | base64 -d 2>/dev/null)
expect_eq "Writ token names the workload" "deploy-agent@writ-demo writ:render" "$(printf '%s' "$claims" | jq -r '"\(.sub) \(.aud[0])"')"

step "Exchanged tokens are enforced like any other"
out=$(./bin/mcpprobe -url "$GW/mcp" -subject-token-file "$TMP/deploy.tok" call trigger_deploy '{"serviceId":"srv-sim-staging-api"}' 2>/dev/null | jq -r '.[0].text' | jq -r .status 2>/dev/null)
expect_eq "deploy-agent (render:destructive) can deploy staging" created "$out"
out=$(./bin/mcpprobe -url "$GW/mcp" -subject-token-file "$TMP/deploy.tok" call trigger_deploy '{"serviceId":"srv-sim-prod-api"}' 2>/dev/null | jq -r '.[0].text')
expect_contains "but not production (protected environment)" 'protected environment "production"' "$out"
satoken readonly-agent --audience writ:render >"$TMP/ro.tok"
out=$(./bin/mcpprobe -url "$GW/mcp" -subject-token-file "$TMP/ro.tok" call trigger_deploy '{"serviceId":"srv-sim-staging-api"}' 2>/dev/null | jq -r '.[0].text')
expect_contains "readonly-agent (render:read) can't deploy" "(it grants: render:read)" "$out"

step "Bad exchanges are refused (negative cases)"
satoken default >"$TMP/default-apiserver.tok"
expect_eq "a pod's default token (API-server audience): invalid_grant" invalid_grant "$(exchange "$TMP/default-apiserver.tok" | jq -r .error)"
satoken default --audience writ:render >"$TMP/default.tok"
expect_eq "right audience but no grant: unauthorized_client" unauthorized_client "$(exchange "$TMP/default.tok" | jq -r .error)"
satoken deploy-agent --audience writ:files >"$TMP/files.tok"
expect_eq "token meant for another gateway: invalid_grant" invalid_grant "$(exchange "$TMP/files.tok" | jq -r .error)"
expect_eq "asking for more than the grant: invalid_scope" invalid_scope "$(exchange "$TMP/ro.tok" render:destructive | jq -r .error)"
expect_eq "asking for less works (scope narrowing)" render:read "$(exchange "$TMP/deploy.tok" render:read | jq -r .scope)"
printf 'not-a-jwt' >"$TMP/garbage.tok"
expect_eq "garbage: invalid_grant" invalid_grant "$(exchange "$TMP/garbage.tok" | jq -r .error)"

step "The audit log and token list show the workloads"
out=$(run "./bin/writ audit tail -url $ADMIN -n 4")
printf '%s\n' "$out" | sed 's/^/     /' | cut -c1-150
expect_contains "WHO shows deploy-agent@writ-demo" "deploy-agent@writ-demo" "$out"
toks=$(./bin/writ token list -url "$ADMIN")
expect_contains "pod-bound token's task names the pod" "pod writ-demo/$pod" "$toks"

step "Removing a grant with kubectl rolls the gateway and revokes exchange"
show "kubectl patch mcpupstream render --type json -p '[{\"op\":\"remove\",\"path\":\"/spec/serviceAccountGrants/1\"}]'"
k -n writ-demo patch mcpupstream render --type json -p '[{"op":"remove","path":"/spec/serviceAccountGrants/1"}]' >/dev/null
for _ in $(seq 1 60); do
	[ "$(k -n writ-demo get cm writ-gw-render -o jsonpath='{.data.grants\.json}' | jq length)" = 1 ] && break
	sleep 0.5
done
sleep 2
settled
forward
expect_eq "readonly-agent can no longer exchange" unauthorized_client "$(exchange "$TMP/ro.tok" | jq -r .error)"
expect_eq "deploy-agent still can" render:destructive "$(exchange "$TMP/deploy.tok" | jq -r .scope)"
run "k apply -f deploy/k8s/demo/mcpupstream-render.yaml" | sed 's/^/     /'

if [ "${KEEP_RUNNING:-0}" = 1 ]; then
	step "Leave the cluster running"
	note "KEEP_RUNNING=1; delete it with: make kind-down"
else
	step "make kind-down deletes the cluster"
	[ -n "$PF_PID" ] && kill "$PF_PID" 2>/dev/null
	PF_PID=""
	run "make kind-down" >/dev/null
	expect_eq "cluster gone" "" "$(kind get clusters 2>/dev/null | grep -x writ)"
	rm -f "$KCFG"
fi

summary
