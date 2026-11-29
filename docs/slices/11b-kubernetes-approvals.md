# Slice 11b: Approvals on Kubernetes

**Status:** done · **Cost:** offline (kind) · **Script:** [`scripts/validate/slice-11b.sh`](../../scripts/validate/slice-11b.sh)

## Goal

Bring slice 11's approver experience to clusters. Gateways store calls that
need approval as `AccessRequest` objects, and one approvals site serves every
gateway and replica. The API server itself enforces that only the approvals
site can approve, so approvals always carry a verified SSO identity.

## What shipped

| Piece | Where | Why it matters |
|---|---|---|
| `AccessRequest` CRD | `deploy/k8s/crds/writ.dev_accessrequests.yaml` | The request (immutable) and its decision in `status` (final once decided), enforced with CEL. |
| Admission policy | `deploy/k8s/controller/accessrequest-policy.yaml` | Only the site approves or denies; only gateways create, expire, or cancel. Applies to cluster admins too. |
| Gateway queue | `internal/k8sapprove` (`Queue`), `-k8s-approvals` | Creates and polls AccessRequests; cancels them on shutdown; settles timer-vs-approval races through the API server. |
| Cluster approvals site | `writ approvals-site`, `deploy/k8s/approvals/` | Slice 11's site over every AccessRequest (`k8sapprove.Store`), with policy from the controller and notifications from one place. |
| Least-privilege RBAC | `writ-gateway` and `writ-approvals` ClusterRoles | Gateways: their namespace's AccessRequests only. Site: read requests, write decisions. The controller can bind only `writ-gateway`. |
| Demo | `deploy/k8s/demo/` | Dev IdP and inbox in the cluster, approvers in the `WritPolicy`, and a `deploy-prod` Job that asks to deploy production. |
| Decision record | [ADR 0015](../adr/0015-kubernetes-approvals.md) | Design, enforcement, and the controller bug found along the way. |

```
agent Job ──▶ gateway pod A or B ── creates ──▶ AccessRequest apr-… (Pending)   [writ-demo]
                     ▲                                │
                     │ polls                          │ lists, notifies, decides
                     └──── status: Approved ◀──────── approvals site  [writ-system] ◀── bob (SSO)
          API server: spec immutable · decision final · only the site approves (admission policy)
```

## Validate automatically

```sh
cd ~/repos/writ
make stop   # the Docker servers use the same local ports
make validate SLICE=11b
```

Expected: `All 42 checks passed.` It creates the `writ` kind cluster and
deletes it at the end; `KEEP_RUNNING=1` keeps it.

## Validate by hand

Run these from `~/repos/writ`. Each block is safe to paste as-is.

### 1. Create the cluster and require approval for production

```sh
make stop; make build && make kind-up
k() { kubectl --kubeconfig .writ/kubeconfig "$@"; }
k patch writpolicy default --type merge -p '{"spec":{"upstreams":{"render":{"protectedAction":"approve","approvalTimeoutSeconds":300}}}}'
k -n writ-demo patch mcpupstream render --type merge -p '{"spec":{"replicas":2}}'
```

In a second terminal (leave it running):

```sh
cd ~/repos/writ && make kind-forward
```

### 2. A secretless agent asks to deploy production

```sh
k apply -f deploy/k8s/demo/deploy-job.yaml
sleep 5; k -n writ-demo get accessrequests
```

Expected: one AccessRequest, `PHASE` `Pending`, tool `trigger_deploy`,
agent `deploy-agent@writ-demo`.

### 3. Nobody can approve with kubectl, not even a cluster admin

```sh
ID=$(k -n writ-demo get accessrequests -o jsonpath='{.items[0].metadata.name}')
k -n writ-demo patch accessrequest $ID --subresource=status --type merge -p '{"status":{"phase":"Approved","approver":"me"}}'
k -n writ-demo patch accessrequest $ID --type merge -p '{"spec":{"tool":"list_services"}}'
```

Expected: `only the Writ approvals site can approve or deny …`, then
`an AccessRequest's request is immutable`.

### 4. Approve on the site

Open <http://localhost:8797> (the Slack stand-in) and click the
**Review request** link, or open `http://localhost:8795/r/<ID>`. Sign in as
**mallory@example.net** to see *not an approver*. Sign out, open the link
again, sign in as **bob@example.com**, and click **Approve**. The page shows
the namespace (`writ-demo`) and then *approved*.

```sh
k -n writ-demo get accessrequest $ID
k -n writ-demo logs job/deploy-prod | head -n 6
```

Expected: `Approved` with approver `bob@example.com`, and the Job's output
contains `"status\":\"created\"`. Whichever of the two gateway pods held
the call, it received the decision.

### 5. A gateway restart doesn't leave orphans

```sh
k -n writ-demo delete job deploy-prod
k apply -f deploy/k8s/demo/deploy-job.yaml
sleep 5; k -n writ-demo rollout restart deploy/writ-gw-render
sleep 10; k -n writ-demo get accessrequests
```

Expected: the newest AccessRequest is `Canceled`. On the site it has no
buttons, and the earlier `Approved` one is still listed.

### 6. Clean up

```sh
make kind-down
```

(Press Ctrl-C in the port-forward terminal first.)

## Production notes

- Create the `writ-approvals` ConfigMap and Secret in `writ-system` (see
  `deploy/k8s/approvals/kustomization.yaml`) with your IdP's issuer, client
  ID and secret, the site's public HTTPS URL, and a Slack webhook URL; then
  `kubectl apply -k deploy/k8s/approvals` and expose the `writ-approvals`
  Service through your ingress.
- List approvers in `WritPolicy.spec.approvers`.
