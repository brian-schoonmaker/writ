# Slice 9: Kubernetes controller

**Status:** done · **Cost:** offline (kind) · **Script:** [`scripts/validate/slice-09.sh`](../../scripts/validate/slice-09.sh)

## Goal

Manage Writ the way platform teams manage everything else on Kubernetes.
`kubectl apply` a `WritPolicy` and every gateway enforces it within seconds;
`kubectl apply` an `MCPUpstream` and the controller runs a hardened gateway
for it. Status tells you whether each change took effect.

## What shipped

| Piece | Where | Why it matters |
|---|---|---|
| API types | `api/v1alpha1` | `WritPolicy` (cluster-scoped; only `default` is served) and `MCPUpstream` (namespaced). |
| CRDs | `deploy/k8s/crds` | Schema validation (enums, ranges, a CEL rule for `url`), status subresources, printer columns, short names `wpol` and `mcpup`. Hand-maintained; `crd_test.go` guards against drift. |
| Controller | `internal/controller`, `cmd/writ-controller` | Builds the policy bundle from embedded Rego + `WritPolicy` and serves it (`:8181`, ETags, every replica); runs a gateway Deployment/Service/ConfigMap per `MCPUpstream`, owned for garbage collection. |
| Manifests | `deploy/k8s` (`kubectl apply -k`) | Controller with least-privilege RBAC (no Secrets), `restricted` Pod Security. |
| Demo | `deploy/k8s/demo` | Render simulator, `MCPUpstream render`, `WritPolicy default`. |
| Make targets | `make kind-up`, `kind-forward`, `kind-down` | Separate kubeconfig (`.writ/kubeconfig`): your contexts are untouched. |
| CI | `.github/workflows/ci.yml` (`kind` job) | Runs this slice's script on a real kind cluster. |
| Decision record | [ADR 0012](../adr/0012-kubernetes-controller.md) | Controller-as-bundle-service, safety defaults, hardening. |

Also: the `writ:dev` image now declares a numeric user (`65532`) so
Kubernetes can verify `runAsNonRoot`.

```
kubectl apply WritPolicy ──▶ writ-controller ──bundle (ETag, 1–2s polls)──▶ gateway pods
kubectl apply MCPUpstream ─▶ writ-controller ──creates──▶ ConfigMap + Deployment + Service (writ-gw-<name>)
```

## Validate automatically

```sh
cd ~/repos/writ
make validate SLICE=9
```

Expected: `All 32 checks passed.` It creates the `writ` kind cluster (a few
minutes the first time), exercises it, and deletes it at the end; use
`KEEP_RUNNING=1` to keep it.

## Validate by hand

Run these from `~/repos/writ`. Each block is safe to paste as-is.

### 1. Create the cluster and deploy

```sh
make build && make kind-up
kubectl config current-context
```

Expected: rollouts for `writ-controller`, `rendersim`, and `writ-gw-render`,
then `Ready.`. Your current context is whatever it was before (`kind-writ`
lives only in `.writ/kubeconfig`).

### 2. Set up a kubectl shortcut and look at the resources

```sh
k() { kubectl --kubeconfig .writ/kubeconfig "$@"; }
k get writpolicies,mcpupstreams -A
k -n writ-demo get deploy,svc,cm -l app.kubernetes.io/managed-by=writ-controller
```

Expected: `writpolicy/default` `True Compiled <revision>`;
`mcpupstream/render` `True http://writ-gw-render.writ-demo.svc:8080/mcp`; and
the `writ-gw-render` Deployment, Service, and ConfigMap the controller created.

### 3. Reach the gateway

In a second terminal (leave it running):

```sh
cd ~/repos/writ && make kind-forward
```

Back in the first terminal:

```sh
./bin/mcpprobe -url http://localhost:8794/mcp call trigger_deploy '{"serviceId":"srv-sim-staging-api"}' | jq -r '.[0].text' | cut -c1-60
./bin/mcpprobe -url http://localhost:8794/mcp call trigger_deploy '{"serviceId":"srv-sim-prod-api"}' | jq -r '.[0].text'
```

Expected: a new staging deploy, then
`writ: denied by policy: service srv-sim-prod-api (api-production) is in protected environment "production"; ...`.

### 4. Change the policy with kubectl

```sh
k patch writpolicy default --type merge -p '{"spec":{"upstreams":{"render":{"mode":"readonly"}}}}'
sleep 3
./bin/mcpprobe -url http://localhost:8794/mcp call trigger_deploy '{"serviceId":"srv-sim-staging-api"}' | jq -r '.[0].text'
k get writpolicy default
```

Expected: `writ: denied by policy: upstream "render" is read-only; trigger_deploy is a destructive tool`,
and a new `REVISION` on the policy.

### 5. The API server rejects an invalid policy (negative case)

```sh
k patch writpolicy default --type merge -p '{"spec":{"upstreams":{"render":{"mode":"chaos"}}}}'
```

Expected: `... spec.upstreams.render.mode: Unsupported value: "chaos": supported values: "readwrite", "readonly"`.

### 6. Hardening checks

```sh
k auth can-i get secrets --as system:serviceaccount:writ-system:writ-controller -n writ-demo
k -n writ-demo get svc writ-gw-render -o jsonpath='{.spec.ports[*].port}'; echo
curl -s http://localhost:9794/healthz
```

Expected: `no` (the controller can't read Secrets), `8080` (the Service
exposes only MCP), and `ok`: the admin API is reachable only through your
port-forward.

### 7. Restore the policy, then delete the upstream

```sh
k apply -f deploy/k8s/demo/writpolicy.yaml
k -n writ-demo delete mcpupstream render
sleep 5
k -n writ-demo get deploy,svc writ-gw-render
```

Expected: `NotFound` errors; the gateway was garbage-collected with its
`MCPUpstream`. (The port-forward in the other terminal stops; press Ctrl-C.)

### 8. Clean up

```sh
make kind-down
```

## Troubleshooting

- **`make kind-up` is slow the first time:** kind pulls its node image.
- **A pod is stuck in `CreateContainerConfigError`:** rebuild with
  `make kind-up`; the image must run as a numeric user for `runAsNonRoot`.
- **Changes to Go code don't show up:** `make kind-up` rebuilds `writ:dev`,
  loads it into the cluster, and restarts the controller and gateways.
