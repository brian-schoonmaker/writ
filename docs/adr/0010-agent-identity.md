# 10. Agent identity: short-lived, delegated, per-gateway tokens

Date: 2026-11-28 · Status: accepted

> **Updated by [ADR 0022](0022-admin-token.md):** issuing and revoking need the admin token, not a
> CSRF header. **Updated by [ADR 0038](0038-tool-and-environment-scopes.md):** scopes can also
> name one tool, or one environment.

## Context

Until now Writ knew callers only by the `clientInfo` they claimed during
MCP initialization. Policy, approvals, and the audit log need to know *which
agent* is acting, *for whom*, and *what it was granted*, with something an
agent can't forge and that stops working quickly if leaked.

## Decision

- **Tokens:** Ed25519-signed JWTs (`alg: EdDSA`), 15-minute default lifetime,
  24-hour maximum. Each gateway generates its own signing key on first start
  (PKCS#8 PEM, mode 0600, next to its audit log) and publishes the public key
  at `/.well-known/jwks.json` on the admin listener.
- **Claims follow RFC 8693 delegation:** `sub` is the principal (the person),
  `act.sub` is the agent acting for them; plus `task`, an OAuth-style `scope`
  string, `jti`, and `aud`/`iss` = `writ:<upstream>`. A token is accepted
  only by the gateway that issued it.
- **Scopes are coarse and hierarchical:** `<upstream>:read` <
  `:write` < `:destructive`, or `<upstream>:*` / `*`. Policy, not the token,
  decides what they mean, and scopes never bypass other rules (protected
  environments, read-only mode, approvals).
- **Verification before MCP:** a request with a bearer token must verify
  (signature, algorithm pinned to EdDSA, audience, issuer, expiry with 5s
  leeway, not revoked) or it gets 401 with an RFC 6750 challenge. Sessions are
  bound to the identity, so another caller can't reuse a session ID (403).
- **Anonymous calls are a policy decision:** requests without a token reach
  policy with no `agent`; `allow_anonymous` in `data.json` decides
  (off by default since [ADR 0023](0023-safe-defaults.md)). The dev setup
  allows them (earlier demos keep working). A missing or malformed setting denies.
- **Issuance and revocation live on the admin plane** (`writ token issue |
  list | revoke`), localhost-only, with the same CSRF header requirement as
  approvals. Every issued token is recorded (never the token itself);
  revocations persist across restarts.
- **The identity flows everywhere:** policy input `agent`, audit columns
  `agent`, `on_behalf_of`, `token_id`, and approval requests.

## Consequences

- Agents carry credentials that expire in minutes and grant only what was
  asked for; a leaked token is bounded in time and scope and can be revoked.
- Tokens from one gateway don't work on another. [ADR 0013](0013-workload-identity.md) adds exchanging an
  external identity (Kubernetes service account) for a gateway token.
- Issuing a token requires access to the admin listener. The approver and
  issuer names on the admin plane are still self-asserted.
- Found while building it: Rego treats `null` as defined, so "no agent" has to
  be checked with `is_object`, and settings must be compared to `true`
  explicitly to fail closed when missing. Both have regression tests.
