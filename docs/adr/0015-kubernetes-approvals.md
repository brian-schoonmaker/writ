# 15. Approvals on Kubernetes: AccessRequests, one approvals site, decisions enforced by the API server

Date: 2026-11-29 · Status: accepted

## Context

[ADR 0014](0014-approver-experience.md) put approvals behind SSO, but pending requests lived in one
gateway's memory and the site ran inside that gateway. On Kubernetes that
breaks down: a gateway can have several replicas, pods come and go, and
every gateway would need its own site, OIDC client, and webhook secret.

## Decision

- **Requests are `AccessRequest` objects** in the gateway's namespace. The
  gateway creates one when policy requires approval, marks it Pending, and
  polls it. The **decision lives in `status`** (phase, approver, via,
  comment, resolvedAt).
- **One approvals site for the cluster** (`writ approvals-site`, its own
  Deployment in `writ-system`) lists AccessRequests across namespaces and
  writes decisions. It's the same site (SSO, links, approver
  policy from the controller's bundle) behind a `Store` interface. It also
  sends the notifications (polling the list), so the webhook secret lives in
  one place rather than in every gateway.
- **The API server enforces who decides**, for every client including
  cluster admins:
  - the CRD makes `spec` immutable and the decision final (CEL: once
    `status.phase` leaves Pending it can't change), and requires an
    approver for Approved/Denied;
  - the `writ-accessrequests` ValidatingAdmissionPolicy lets only the site's
    ServiceAccount set Approved or Denied, and only a gateway ServiceAccount
    (`writ-gw-*` in the request's namespace) create requests or set
    Pending, Expired, or Canceled.
  Approving with `kubectl` is therefore impossible by design: every
  approval carries a verified SSO identity and passed approver policy.
- **Least privilege.** Gateways get a namespaced RoleBinding to the fixed
  `writ-gateway` ClusterRole (create/get AccessRequests, patch their
  status). The controller can bind only that role (`bind` with
  `resourceNames`), so it can't grant anything else. The site can read
  AccessRequests and patch their status, nothing more. Neither reads
  Secrets.
- **Races resolve in the API server.** When a gateway's timer fires it
  writes Expired; if the site's approval got there first, the CRD rule
  refuses the write and the gateway honors the approval. Both sides always
  agree on the outcome.
- **No orphans.** On SIGTERM a gateway cancels its waiting calls and marks
  their AccessRequests Canceled before draining, so the site never offers an
  Approve button for a call nobody is waiting for. A Pending request past
  its expiry (its pod was killed) is shown as expired and can't be approved.

## Consequences

- Any gateway replica can hold a request and the site decides it; the
  record outlives the pod. The waiting call itself still ends with its pod
  (the agent's connection does), which is the honest outcome.
- The site polls rather than watches (simple, a few requests per second
  across the cluster); a watch can replace it if volume grows.
- Request IDs are names, unique across namespaces in practice (random); the
  site finds a request with a cluster-wide field selector.
- AccessRequests would accumulate, so the controller deletes ended ones after 7
  days, and all but the newest 200 of each gateway (added 2026-12-28). An agent
  can cause thousands a day, and the site reads them all. The controller can list
  and delete requests, but not create, change, or decide them. Deleting one that a
  call waits on only makes that call time out.
- Found during validation: the controller replaced the gateway pod
  template's annotations with its config hash, silently undoing
  `kubectl rollout restart` (including `make kind-up`'s restart that picks up
  a new image). It now sets its annotation without removing others, with a
  regression test.
