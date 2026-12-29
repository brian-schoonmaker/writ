# 14. Approvers sign in with SSO on an approvals site; policy decides who may approve

Date: 2026-11-29 · Status: accepted

> **Updated by [ADR 0022](0022-admin-token.md):** beside an approvals site, the admin API can't
> decide requests. **And by [ADR 0037](0037-approval-needs-a-person.md):** a call that
> needs approval must say whom the agent acts for.

## Context

Since [ADR 0009](0009-human-approval.md), a call that policy sends for approval is resolved through the
admin API (`writ approve`, or the admin page). The admin API listens on
loopback and trusts whatever approver name it is given, so only someone with
a shell on the gateway host can approve, and the audit log records a
self-declared name. A first attempt on Kubernetes resolved approvals with
`kubectl` on an `AccessRequest` object, which has the same problem: the
people who should approve a production deploy (an on-call lead, a service
owner) often have neither host nor cluster access.

## Decision

- **An approvals site** on its own listener (`-approvals-listen`), separate
  from both the agent port and the admin API, meant to sit behind normal
  HTTPS ingress.
- **Approvers sign in with OpenID Connect**: authorization code flow with
  PKCE (S256), `state` and `nonce`, an RS256 ID token checked for issuer,
  audience, expiry, and `email_verified`. Any standard IdP works (Google,
  Okta, Entra ID, Dex). The session is an HMAC-signed, HttpOnly,
  SameSite=Lax cookie (Secure on HTTPS), 8 hours by default; the key is
  random per process, so a restart signs everyone out.
- **Every request has a shareable link** (`/r/<id>`). Opening it signed out
  goes through SSO and lands back on the request; only local paths are
  accepted as return targets.
- **Policy decides who may approve** (`data.writ.approvals.decision`, with
  the approver's verified email and the request). The default Rego reads
  `data.writ.approvers` (emails or `@domain` per upstream, `*` for all) and
  enforces a **two-person rule**: the person an agent acts for can't approve
  its calls. With no approvers configured, nobody can approve on the site
  (fail closed). Denying needs the same permission, so anyone who can sign
  in can't block changes either. Policy is checked when the page is shown
  (to explain why there are no buttons) and again on every submit.
- **Forms are protected** by a per-session CSRF token, an Origin check, and
  SameSite cookies; pages send CSP (`form-action 'self'`,
  `frame-ancestors 'none'`, no scripts), `X-Frame-Options: DENY`,
  `Referrer-Policy: same-origin` (not `no-referrer`, which makes browsers send `Origin: null` on form posts), and `Cache-Control: no-store`.
- **The audit log records the verified email** as the approver, and each
  request records `via: sso` (or `via: admin` for the admin API).
- **Notifications** go to a Slack-compatible incoming webhook
  (`-approvals-webhook-env`): one message when a call starts waiting (with
  the link) and one when it's decided or expires. They are best-effort: sent
  in the background, never blocking or denying a call, and the webhook URL
  (a secret) is kept out of logs.
- **Offline development stand-ins** in `writ-dev`: an OIDC provider where
  you sign in by clicking a user, and a webhook inbox. The IdP is strict
  about the protocol (PKCE, exact redirect URIs, single-use 60-second codes,
  client secret) so Writ's real client code is what gets exercised. Both
  carry "not for production" warnings.

## Consequences

- Approving no longer needs host or cluster access, and every approval is
  tied to a verified identity that policy checked.
- The admin API's approve/deny stays as a break-glass path for operators on
  the host; it is still loopback-only, and its entries say `via: admin`.
- Pending requests still live in one gateway's memory, so the site must be
  served by the gateway that holds them. On Kubernetes, `AccessRequest`
  storage removes that limit and runs the site as its own Deployment
  ([ADR 0015](0015-kubernetes-approvals.md)).
- A per-process session key means a restart signs approvers out; a
  configured key can come later if that matters.
- Slack interactive buttons (approve inside Slack) are deliberately out of
  scope: they need a public callback URL and request signing, and the link
  to the SSO-protected page already works from Slack, email, or a ticket.
