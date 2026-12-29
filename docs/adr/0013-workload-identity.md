# 13. Workload identity: exchange Kubernetes ServiceAccount tokens for Writ tokens

Date: 2026-11-29 · Status: accepted

> **Updated 2026-12-28:** the grants are in the gateway's pod template, not in a
> ConfigMap ([ADR 0036](0036-policy-over-https.md)). They can also name the person a
> workload acts for ([ADR 0037](0037-approval-needs-a-person.md)).

## Context

The tokens of [ADR 0010](0010-agent-identity.md) are issued by an operator through the admin API. An agent
running as a Kubernetes workload would need that token stored somewhere (a
Secret), rotated, and protected: the long-lived-credential problem Writ
exists to remove. Kubernetes already gives every pod a short-lived, signed,
audience-scoped identity: the projected ServiceAccount token.

## Decision

- **OAuth 2.0 Token Exchange (RFC 8693)** at `POST /token` on the gateway's
  agent-facing listener. The agent sends its projected ServiceAccount token
  (`subject_token_type=urn:ietf:params:oauth:token-type:jwt`) and receives a
  Writ token (`issued_token_type` jwt, `token_type` Bearer, `expires_in`,
  `scope`). Errors use RFC 6749 codes: `invalid_grant`, `unauthorized_client`,
  `invalid_scope`, `unsupported_grant_type`, `invalid_request`.
- **Verification like workload-identity federation**, not TokenReview: the
  gateway reads the cluster's OIDC discovery document and signing keys
  (`/.well-known/openid-configuration`, `/openid/v1/jwks`) and checks RS256,
  issuer, expiry, and **audience = `writ:<upstream>`**. A pod's default
  token (audience: the API server) is refused, so it can't be replayed
  here. Service account issuer discovery is readable by every
  ServiceAccount by default, so the gateway needs **no RBAC at all**. Keys
  are cached, refreshed every 10 minutes, and refetched (at most every 30s)
  when an unknown `kid` appears.
- **Grants live on the `MCPUpstream`** (`serviceAccountGrants`: namespace,
  ServiceAccount, scopes), rendered by the controller into the gateway's
  ConfigMap. A config hash on the pod template rolls the gateway when grants
  change. Requested scopes may narrow the grant using the same hierarchy as
  policy (`destructive` ⊇ `write` ⊇ `read`), never widen it.
- **The issued token never outlives the exchanged one** (min of 15 minutes
  and the subject token's remaining life). Agent = `<serviceaccount>@<namespace>`;
  task = `pod <namespace>/<pod>` for pod-bound tokens. Everything downstream
  (scopes, policy, approvals, audit) is unchanged.
- **Each gateway runs as its own ServiceAccount**, created and owned by the
  controller, with no permissions.
- The demo agent Job sets `automountServiceAccountToken: false` and mounts
  only a projected token for `writ:render`: no Secret, no API key, no
  API-server credential.

## Consequences

- Agents in a cluster hold nothing long-lived; access follows the workload's
  identity and disappears with it.
- Signature-based verification doesn't notice a deleted ServiceAccount
  before its token expires (TokenReview would). Projected tokens are
  short-lived and pod-bound, and grants are explicit, so the window is small.
  TokenReview could be added for clusters that want it, at the cost of an
  RBAC binding (`system:auth-delegator`).
- MCP sessions live in one gateway pod's memory. The gateway Service uses
  `sessionAffinity: ClientIP`; a client whose pod goes away must start a new
  session. Found during validation: a session opened during a rollout can hit
  the old pod. Shared session state is future work.
- Found during validation: the API server serves `/openid/v1/jwks` only as
  `application/jwk-set+json`; the client asks for it explicitly, and the test
  fake now enforces it.
