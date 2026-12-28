# 12. Kubernetes: the controller serves the policy bundle and runs gateways

Date: 2026-11-28 · Status: accepted

> **Updated 2026-12-26:** `storage` on an `MCPUpstream` keeps the gateway's files
> on a PersistentVolumeClaim, with one replica, since SQLite has one writer. The
> claim has no owner and the controller can't delete claims, so records outlive
> the gateway.

> **Updated 2026-12-28:** the bundle is served over HTTPS, and the controller can read
> one Secret, its own key. A gateway's configuration is in its pod template, not in a
> ConfigMap ([ADR 0036](0036-policy-over-https.md)).

## Context

Platform teams manage access policy as Kubernetes resources, reviewed in Git
and applied with `kubectl` or GitOps. Writ needs a Kubernetes API that fits
that workflow without a second policy path: ADR 0007 requires that gateways
receive policy the same way everywhere.

## Decision

- **Two CRDs, group `writ.dev/v1alpha1`:**
  - `WritPolicy` (cluster-scoped): the policy data from
    `policies/writ/data.json`, as a typed, validated spec (`allowAnonymous`,
    `defaultMode`, per-upstream `mode`, `environments`,
    `protectedEnvironments`, `protectedAction`, `approvalTimeoutSeconds`).
    Only the object named `default` is served; others report
    `Ready=False, NotDefault`. One clear source of truth beats merge rules.
  - `MCPUpstream` (namespaced): an MCP server to put behind a gateway (`url`,
    `preset`, `credentialsSecretRef`, `replicas`).
- **The controller is the bundle service.** It builds a bundle from the
  embedded Rego (`policies.FS`) plus the `WritPolicy` spec and serves it on
  `:8181` with ETags, on every replica (not only the leader). Gateways use
  the same OPA config format as Docker and production; only the URL differs.
  A `kubectl apply` reaches gateways at their next poll (about 1–2s).
- **Fail safe in both directions.** Before any `WritPolicy` exists, or after
  `default` is deleted, the controller serves a built-in default that
  denies every call. When it restarts it serves nothing until it has read the
  `WritPolicy`, so gateways keep the policy they have. A bundle that fails to build sets `Ready=False,
  CompileFailed` and the last good bundle stays in force. Invalid values are
  rejected by the API server's schema validation before the controller sees
  them.
- **The controller runs gateways.** Each `MCPUpstream` gets a ConfigMap (OPA
  config), Deployment, and Service named `writ-gw-<name>`, owned by the
  `MCPUpstream` so deletion garbage-collects them. Status reports `Ready`,
  the in-cluster endpoint, and available replicas.
- **Least privilege.** The controller's ClusterRole covers its CRDs,
  Deployments, Services, ConfigMaps, and Events, and **not Secrets**: gateway
  pods reference the upstream credential through `secretKeyRef`, resolved by
  the kubelet. Gateway pods run as UID 65532 with `runAsNonRoot`, a read-only
  root filesystem, all capabilities dropped, and the `RuntimeDefault` seccomp
  profile; both namespaces enforce the `restricted` Pod Security Standard.
  The gateway's admin API binds to the pod's loopback (`127.0.0.1:9090`), so
  it's reachable only through `kubectl port-forward`, which itself needs RBAC
  on `pods/portforward`. It isn't on the Service.
- **Hand-maintained CRDs and deepcopy.** Generating them with
  `controller-gen` was blocked in the development environment (running a
  third-party tool via `go run …@version`). The manifests and deepcopy
  methods are therefore written by hand; `crd_test.go` compares every CRD
  schema with the Go types field by field and fails on drift in either
  direction, and `TestDeepCopyIsDeep` checks that copies share no memory.
  Switching to `controller-gen` later is a drop-in change.

## Consequences

- Policy changes go through the Kubernetes API (RBAC, audit, GitOps) and keep
  the bundle-based delivery and decision logs from ADR 0007.
- Gateway state (audit log, tokens, signing key) uses `emptyDir`
  for now: it's lost when a pod is rescheduled. Persistent volumes or a shared
  store can come later.
- `MCPUpstream` supports HTTP upstreams; stdio servers need a gateway image
  with their runtime (see ADR 0011) and aren't modeled yet.
- The `NotDefault` singleton rule means multi-team clusters share one policy
  object. Per-namespace policies with explicit merge rules are future work.
