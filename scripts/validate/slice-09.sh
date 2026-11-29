#!/usr/bin/env bash
# Slice 9: Kubernetes controller (WritPolicy, MCPUpstream) on kind.
# Human-readable version: docs/slices/09-kubernetes-controller.md
#
#   make validate SLICE=9
#
# Env: SKIP_GO_TEST=1 skips `go test` (CI runs it separately).
#      SKIP_K8S=1     skips this slice (CI's Docker job; a separate job runs it).
#      KEEP_RUNNING=1 leaves the kind cluster up at the end.
#
# Uses its own kubeconfig (.writ/kubeconfig): your ~/.kube/config and current
# context are never touched.

. "$(dirname "$0")/lib.sh"

printf '%sSlice 9 validation%s\n' "$B" "$RST"
if [ "${SKIP_K8S:-0}" = 1 ]; then
	note "skipped (SKIP_K8S=1); CI runs this slice in its kind job"
	exit 0
fi
require go docker curl jq kind kubectl

KCFG=.writ/kubeconfig
k() { kubectl --kubeconfig "$KCFG" "$@"; }
GW=http://localhost:8794/mcp
ADMIN=http://localhost:9794
PF_PID=""
cleanup() {
	[ -n "$PF_PID" ] && kill "$PF_PID" 2>/dev/null
	# Leave the demo policy as committed.
	[ -f "$KCFG" ] && k apply -f deploy/k8s/demo/writpolicy.yaml >/dev/null 2>&1
}
trap cleanup EXIT

before_ctx=$(kubectl config current-context 2>/dev/null || echo none)

forward() {
	[ -n "$PF_PID" ] && kill "$PF_PID" 2>/dev/null
	k -n writ-demo port-forward deploy/writ-gw-render 8794:8080 9794:9090 >/dev/null 2>&1 &
	PF_PID=$!
	for _ in $(seq 1 40); do curl -s -o /dev/null "$ADMIN/healthz" && return; sleep 0.25; done
}

# decide TOOL ARGS: call through the forwarded gateway; "ok" or the error.
# mcpprobe exits non-zero only when the tool call failed.
decide() {
	local out
	if out=$(./bin/mcpprobe -url "$GW" call "$1" "$2" 2>/dev/null); then
		echo ok
	else
		printf '%s' "$out" | jq -r '.[0].text // tostring' 2>/dev/null || printf '%s' "$out"
	fi
}

# until_ok TOOL ARGS: retry until the call is allowed (exact "ok").
until_ok() {
	local out=""
	for _ in $(seq 1 40); do
		out=$(decide "$1" "$2")
		[ "$out" = ok ] && break
		sleep 0.25
	done
	printf '%s' "$out"
}

# until_decision TOOL ARGS PATTERN: retry (gateways poll every 1–2s).
until_decision() {
	local out=""
	for _ in $(seq 1 40); do
		out=$(decide "$1" "$2")
		case "$out" in *$3*) printf '%s' "$out"; return ;; esac
		sleep 0.25
	done
	printf '%s' "$out"
}

step "Unit tests pass (API drift guard, deepcopy, reconcilers)"
if [ "${SKIP_GO_TEST:-0}" = 1 ]; then
	note "skipped (SKIP_GO_TEST=1)"
else
	expect_ok "go test -race ./api/... ./internal/controller/..." "go test -race ./api/... ./internal/controller/..."
fi

step "Binaries build"
expect_ok "go build" "go build -o bin/ ./cmd/..."

step "make kind-up creates the cluster and deploys the controller and demo"
out=$(run "make kind-up")
printf '%s\n' "$out" | grep -E 'successfully rolled out|Ready\.' | sed 's/^/     /'
expect_contains "controller rolled out" 'deployment "writ-controller" successfully rolled out' "$out"
expect_contains "gateway created by the controller rolled out" 'deployment "writ-gw-render" successfully rolled out' "$out"
expect_eq "your current kubectl context is unchanged" "$before_ctx" "$(kubectl config current-context 2>/dev/null || echo none)"

step "The custom resources report Ready"
out=$(run "k get writpolicies,mcpupstreams -A")
printf '%s\n' "$out" | sed 's/^/     /'
expect_eq "WritPolicy default: Ready=True, Compiled" "True Compiled" \
	"$(k get writpolicy default -o jsonpath='{.status.conditions[?(@.type=="Ready")].status} {.status.conditions[?(@.type=="Ready")].reason}')"
REV1=$(k get writpolicy default -o jsonpath='{.status.bundleRevision}')
expect_eq "bundle revision reported" yes "$([ ${#REV1} -eq 12 ] && echo yes || echo no)"
expect_eq "MCPUpstream render: Ready=True, GatewayAvailable" "True GatewayAvailable" \
	"$(k -n writ-demo get mcpupstream render -o jsonpath='{.status.conditions[?(@.type=="Ready")].status} {.status.conditions[?(@.type=="Ready")].reason}')"
expect_eq "endpoint reported" "http://writ-gw-render.writ-demo.svc:8080/mcp" "$(k -n writ-demo get mcpupstream render -o jsonpath='{.status.endpoint}')"

step "The controller created the gateway objects, owned by the MCPUpstream"
owners=$(k -n writ-demo get deploy,svc,cm writ-gw-render -o jsonpath='{range .items[*]}{.kind}={.metadata.ownerReferences[0].kind}/{.metadata.ownerReferences[0].name} {end}')
printf '     %s\n' "$owners"
expect_eq "Deployment, Service, ConfigMap all owned by MCPUpstream/render" \
	"Deployment=MCPUpstream/render Service=MCPUpstream/render ConfigMap=MCPUpstream/render " "$owners"
expect_contains "gateways load policy from the controller's bundle service" "url: http://writ-controller.writ-system.svc:8181" \
	"$(k -n writ-demo get cm writ-gw-render -o jsonpath='{.data.opa\.yaml}')"

step "Hardening: least privilege for the controller and gateways"
expect_eq "the controller can't read Secrets" no "$(k auth can-i get secrets --as system:serviceaccount:writ-system:writ-controller -n writ-demo 2>/dev/null)"
expect_eq "the gateway Service exposes only the MCP port (admin stays in the pod)" 8080 "$(k -n writ-demo get svc writ-gw-render -o jsonpath='{.spec.ports[*].port}')"
expect_contains "admin binds to the pod's loopback" "-admin-listen=127.0.0.1:9090" "$(k -n writ-demo get deploy writ-gw-render -o jsonpath='{.spec.template.spec.containers[0].args}')"
expect_eq "the image runs as numeric UID 65532 (distroless nonroot)" "65532:65532" "$(docker inspect writ:dev --format '{{.Config.User}}')"
expect_eq "gateway pods: runAsNonRoot and a read-only root filesystem (kubelet-enforced)" "true true" \
	"$(k -n writ-demo get deploy writ-gw-render -o jsonpath='{.spec.template.spec.securityContext.runAsNonRoot} {.spec.template.spec.containers[0].securityContext.readOnlyRootFilesystem}')"
expect_eq "namespaces enforce the restricted Pod Security Standard" "restricted restricted" \
	"$(k get ns writ-system -o jsonpath='{.metadata.labels.pod-security\.kubernetes\.io/enforce}') $(k get ns writ-demo -o jsonpath='{.metadata.labels.pod-security\.kubernetes\.io/enforce}')"

step "Through the gateway: staging deploys work, production is protected"
forward
expect_contains "staging deploy allowed" "ok" "$(decide trigger_deploy '{"serviceId":"srv-sim-staging-api"}')"
expect_contains "production deploy denied by the WritPolicy" 'protected environment "production"' "$(decide trigger_deploy '{"serviceId":"srv-sim-prod-api"}')"

step "kubectl patch the policy: the gateway enforces it within seconds"
show "kubectl patch writpolicy default --type merge -p '{\"spec\":{\"upstreams\":{\"render\":{\"mode\":\"readonly\"}}}}'"
k patch writpolicy default --type merge -p '{"spec":{"upstreams":{"render":{"mode":"readonly"}}}}' >/dev/null
out=$(until_decision trigger_deploy '{"serviceId":"srv-sim-staging-api"}' "read-only")
printf '     %s\n' "$out"
expect_eq "staging deploy now denied" 'writ: denied by policy: upstream "render" is read-only; trigger_deploy is a destructive tool' "$out"
expect_eq "reads still work" ok "$(decide list_services '{}')"
REV2=$(k get writpolicy default -o jsonpath='{.status.bundleRevision}')
expect_eq "the policy's bundle revision changed" yes "$([ -n "$REV2" ] && [ "$REV2" != "$REV1" ] && echo yes || echo no)"

step "The API server rejects an invalid policy (negative case)"
out=$(k patch writpolicy default --type merge -p '{"spec":{"upstreams":{"render":{"mode":"chaos"}}}}' 2>&1)
printf '     %s\n' "$out"
expect_contains "enum validation" 'Unsupported value: "chaos"' "$out"
expect_eq "the served revision didn't change" "$REV2" "$(k get writpolicy default -o jsonpath='{.status.bundleRevision}')"

step "Only the WritPolicy named default is in effect (negative case)"
cat <<'EOF' | k apply -f - >/dev/null
apiVersion: writ.dev/v1alpha1
kind: WritPolicy
metadata: {name: staging-only}
spec: {allowAnonymous: false}
EOF
reason=""
for _ in $(seq 1 40); do
	reason=$(k get writpolicy staging-only -o jsonpath='{.status.conditions[?(@.type=="Ready")].reason}')
	[ -n "$reason" ] && break
	sleep 0.25
done
expect_eq "other WritPolicy reported NotDefault" NotDefault "$reason"
expect_eq "and it changed nothing" ok "$(decide list_services '{}')"
k delete writpolicy staging-only >/dev/null

step "Deleting the default WritPolicy falls back to the strict built-in default"
k delete writpolicy default >/dev/null
out=$(until_decision list_services '{}' "anonymous calls are not allowed")
printf '     %s\n' "$out"
expect_contains "anonymous calls denied by the built-in default" "requires a Writ agent token" "$out"
run "k apply -f deploy/k8s/demo/writpolicy.yaml" | sed 's/^/     /'
expect_eq "re-applying the demo policy restores access" ok "$(until_ok list_services '{}')"

step "The audit log works in the cluster (via port-forward to the pod's loopback)"
out=$(run "./bin/writ audit tail -url $ADMIN -n 3")
printf '%s\n' "$out" | sed 's/^/     /' | cut -c1-150
expect_contains "events recorded by the in-cluster gateway" "render" "$out"

step "Deleting the MCPUpstream garbage-collects its gateway"
run "k -n writ-demo delete mcpupstream render" | sed 's/^/     /'
gone=""
for _ in $(seq 1 60); do
	if ! k -n writ-demo get deploy writ-gw-render >/dev/null 2>&1 && ! k -n writ-demo get svc writ-gw-render >/dev/null 2>&1; then gone=yes; break; fi
	sleep 0.5
done
expect_eq "Deployment and Service removed" yes "${gone:-no}"
run "k apply -k deploy/k8s/demo" >/dev/null
expect_ok "re-applying the demo recreates the gateway" "for i in \$(seq 1 60); do kubectl --kubeconfig $KCFG -n writ-demo get deploy writ-gw-render >/dev/null 2>&1 && break; sleep 1; done; kubectl --kubeconfig $KCFG -n writ-demo rollout status deploy/writ-gw-render --timeout=120s"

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
