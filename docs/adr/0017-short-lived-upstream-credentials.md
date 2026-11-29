# 17. Short-lived upstream credentials: rotate without restarts, retry once on rejection

Date: 2026-11-29 · Status: accepted

## Context

Agents never see upstream credentials (slice 2), but the gateway still
held one long-lived key for the whole upstream, read once from an
environment variable. Rotating it meant a restart, and a leaked key stayed
valid until someone noticed. The roadmap's open question was whether
Render's API can mint keys programmatically. Render's documentation
describes creating and revoking API keys only in the Dashboard, with no
public API for it, so Writ can't mint Render keys itself.

## Decision

- **Two rotating credential sources** behind the existing
  `CredentialSource` seam, which is asked for the token on every request:
  - `OAuthToken` (`-upstream-oauth-token-url`, `-upstream-oauth-client-id`,
    secret from an environment variable): the OAuth 2.0 client credentials
    grant against a token service. Each credential is cached until a third
    of its lifetime is left, then replaced. If the token service is briefly
    down, the current credential is used until it expires, never after.
    Credentials without `expires_in` are refused: Writ only uses expiring
    credentials from this source.
  - `FileToken` (`-upstream-token-file`): re-reads the file when it changes.
    This is how Kubernetes Secret volumes, Vault Agent, and external-secrets
    deliver rotated keys, and it's the practical path for real Render keys
    today (rotate in the Dashboard, update the Secret).
- **Refresh and retry once.** If the upstream answers 401/403, a source that
  can refresh drops that credential, gets a fresh one, and the request is
  retried once with the same body. A revoked or rotated credential costs
  one extra round trip; the agent never sees it. A credential that's simply
  wrong still fails after one attempt.
- **The controller mounts the upstream Secret as a file** (read-only, no
  subPath, mode 0440 with the gateway's fsGroup) and passes
  `-upstream-token-file`, instead of an environment variable that a running
  pod never sees change.
- **Observable without exposure.** The admin API's `GET /credentials` shows
  the source, a 12-digit SHA-256 fingerprint, expiry, and refresh count. Logs
  record refreshes and rotations by fingerprint. The credential itself never
  appears.
- **Offline stand-in.** The Render simulator can also serve a token endpoint
  (`/oauth/token`, plus `/oauth/revoke` and a fingerprint listing) that
  mints keys lasting seconds, so rotation, expiry, and revocation can be
  demonstrated for free.

## Consequences

- An upstream credential leaked from the gateway is good for minutes, not
  forever, when the upstream (or a broker in front of it) supports
  short-lived credentials.
- The client secret for the token service is long-lived, but it only works
  against that service, which can scope, audit, and revoke what it issues.
  Replacing it with workload identity (for example, the gateway's projected
  ServiceAccount token as an RFC 7523 client assertion) is a natural next
  step.
- With real Render keys, rotation is still a human or pipeline step in the
  Dashboard; Writ makes it a file swap with no restart and no agent impact.
- The MCP session to the upstream survives rotation, because the credential
  is attached per HTTP request.
