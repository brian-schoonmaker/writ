# Slice 10: Workload identity on Kubernetes

**Status:** done · **Cost:** offline (kind) · **Script:** [`scripts/validate/slice-10.sh`](../../scripts/validate/slice-10.sh)

## Goal

Agents running in Kubernetes get Writ tokens without storing any secret. A
pod presents its projected ServiceAccount token to the gateway's `/token`
endpoint (OAuth 2.0 Token Exchange, RFC 8693) and gets a short-lived Writ
token scoped by a grant on the `MCPUpstream`.

(Originally this slice also included `kubectl`-based approvals. Approvers
often don't have cluster access, so that moved to slice 11, the approver
experience, built around SSO instead.)

## What shipped

| Piece | Where | Why it matters |
|---|---|---|
| Token exchange | `internal/exchange` | `POST /token` per RFC 8693; RFC 6749 error codes; scopes can narrow (hierarchically) but never widen; the Writ token never outlives the ServiceAccount token. |
| ServiceAccount verifier | `internal/k8sauth` | OIDC discovery + JWKS, RS256, issuer, **audience `writ:<upstream>`**; key caching and rotation. Needs no RBAC. |
| Minimal API client | `internal/k8sapi` | In-cluster calls without linking client-go into `writ`. |
| Grants | `MCPUpstream.spec.serviceAccountGrants` | Which ServiceAccounts get which scopes; the controller writes them to the gateway's ConfigMap and rolls the gateway when they change. |
| Gateway identity | controller | Each gateway runs as its own ServiceAccount (`writ-gw-<name>`) with no permissions; its Service uses `sessionAffinity: ClientIP`. |
| Secretless agent | `deploy/k8s/demo/agents.yaml`, `agent-job.yaml` | `deploy-agent` (`render:destructive`), `readonly-agent` (`render:read`); a Job with no Secret and no API-server token. |
| `mcpprobe -subject-token-file` | `cmd/mcpprobe` | Does the exchange, then calls the tool: a stand-in for a real agent. |
| Decision record | [ADR 0013](../adr/0013-workload-identity.md) | Why OIDC verification instead of TokenReview, and its trade-offs. |

```
agent pod ── projected token (aud writ:render, 10m) ──▶ gateway POST /token
                                                         verify: RS256 · iss · aud · exp (cluster JWKS)
                                                         grant: writ-demo/readonly-agent → render:read
           ◀── Writ token (agent readonly-agent@writ-demo, ≤ 10m) ──
agent pod ── Authorization: Bearer <Writ token> ──▶ /mcp  (policy, scopes, audit as usual)
```

## Validate automatically

```sh
cd ~/repos/writ
make validate SLICE=10
```

Expected: `All 31 checks passed.` It creates the `writ` kind cluster,
exercises it, and deletes it; `KEEP_RUNNING=1` keeps it.

## Validate by hand

Run these from `~/repos/writ`. Each block is safe to paste as-is.

### 1. Create the cluster

```sh
make build && make kind-up
k() { kubectl --kubeconfig .writ/kubeconfig "$@"; }
k -n writ-demo get cm writ-gw-render -o jsonpath='{.data.grants\.json}'; echo
```

Expected: rollouts complete, then the two grants from the `MCPUpstream`
(`deploy-agent` → `render:destructive`, `readonly-agent` → `render:read`).

### 2. Run a secretless agent pod

```sh
k apply -f deploy/k8s/demo/agent-job.yaml
k -n writ-demo wait --for=condition=complete job/readonly-agent --timeout=90s
k -n writ-demo logs job/readonly-agent | head -n 3
```

Expected: `mcpprobe: exchanged subject token for a Writ token (scope "render:read", expires in …s)`
and the start of the services list. Look at the pod: it has no Secret, no
env vars, and `automountServiceAccountToken: false`. Its only credential is
a 10-minute projected token for audience `writ:render`.

### 3. Exchange a token yourself

In a second terminal (leave it running):

```sh
cd ~/repos/writ && make kind-forward
```

Back in the first terminal:

```sh
k -n writ-demo create token readonly-agent --audience writ:render --duration 10m > /tmp/ro.tok
curl -s http://localhost:8794/token --data-urlencode grant_type=urn:ietf:params:oauth:grant-type:token-exchange --data-urlencode "subject_token=$(cat /tmp/ro.tok)" --data-urlencode subject_token_type=urn:ietf:params:oauth:token-type:jwt | jq 'del(.access_token)'
```

Expected: `issued_token_type` jwt, `token_type` `Bearer`, `scope`
`render:read`, and `expires_in` no more than 600 (the ServiceAccount token's
lifetime).

### 4. The exchanged token is enforced like any other

```sh
./bin/mcpprobe -url http://localhost:8794/mcp -subject-token-file /tmp/ro.tok call trigger_deploy '{"serviceId":"srv-sim-staging-api"}' 2>/dev/null | jq -r '.[0].text'
```

Expected: `writ: denied by policy: agent "readonly-agent@writ-demo"'s token doesn't allow destructive tools on "render" (it grants: render:read)`.

### 5. Bad exchanges are refused (negative cases)

```sh
x() { curl -s http://localhost:8794/token --data-urlencode grant_type=urn:ietf:params:oauth:grant-type:token-exchange --data-urlencode "subject_token=$1" --data-urlencode subject_token_type=urn:ietf:params:oauth:token-type:jwt ${2:+--data-urlencode scope=$2} | jq -r .error; }
x "$(k -n writ-demo create token default)"
x "$(k -n writ-demo create token default --audience writ:render)"
x "$(cat /tmp/ro.tok)" render:destructive
```

Expected: `invalid_grant` (a pod's default token has the API server's
audience), `unauthorized_client` (no grant for `default`), `invalid_scope`
(can't widen `render:read`).

### 6. See who acted

```sh
./bin/writ audit tail -url http://localhost:9794 -n 3
./bin/writ token list -url http://localhost:9794
```

Expected: `readonly-agent@writ-demo` in `WHO`, and exchanged tokens listed
with tasks like `pod writ-demo/readonly-agent-…` or
`service account writ-demo/readonly-agent`.

### 7. Clean up

```sh
rm -f /tmp/ro.tok
make kind-down
```

(Press Ctrl-C in the port-forward terminal first.)

## Troubleshooting

- **`invalid_grant` for a token you expected to work:** check its audience
  is `writ:render` (`--audience writ:render`, or the projected volume's
  `audience`) and that it hasn't expired.
- **A call times out right after `make kind-up`:** the gateway may still be
  rolling; MCP sessions are pod-local. Wait for
  `k -n writ-demo get pods -l app.kubernetes.io/instance=render` to show one
  pod and retry.
