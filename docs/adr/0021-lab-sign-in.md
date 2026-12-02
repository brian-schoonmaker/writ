# 21. Sign-in and policy for a shared scenario lab

Date: 2026-12-02 · Status: accepted

## Context

The lab (ADR 0020) can start gateways, issue tokens inside its sandboxes,
approve calls, and write files. On a developer's machine, loopback-only with
no sign-in is the right default. Teams want to share one, though, which
means people other than its owner reach it over a network.

## Decision

- **Beyond loopback means sign-in.** `writ lab` refuses to listen on a
  non-loopback address without `-oidc-issuer` and `-public-url`. Sign-in
  reuses the approvals site's approach (ADR 0014):
  - the OIDC code flow with PKCE;
  - single-use, signed login state;
  - signed session cookies (`HttpOnly`, `SameSite=Lax`, and `Secure` on
    https);
  - local-only `next` redirects.
- **Policy decides who may do what**, as everywhere in Writ:
  `data.writ.lab.decision` (`policies/writ/lab.rego`) with input
  `{user, action}` and four actions:
  - `view`: setups, scenarios, runs, traces;
  - `edit`: save or delete files;
  - `run`: start runs;
  - `decide`: approve or deny a call a human step waits on.

  `data.writ.lab_access` lists `viewers` and `operators` as emails or
  `@domains`, and an empty list means nobody. The data lives outside the
  rule's package path, which avoids Rego's self-reference. The lab uses the
  policy built into the binary, or a bundle (`-policy-config`), like the
  gateway.
- **Every API route declares its action.** Signed out gets 401, with where
  to sign in; refused gets 403, with the policy's reasons.
  `GET /api/v1/me` reports the mode, the person, and what they may do, so
  the console shows only controls that will work. A 401 sends the browser to
  sign in and back.
- **Decisions are made as yourself.** When signed in, `by` must be the
  session's email or empty. Approving as someone else gets 403, and the
  approver policy sees the real person.
- **Hosts and origins.** Requests must name a loopback host or the lab's
  public host. Writes must be JSON from the same origin (unchanged from
  slice 17).

## Consequences

- A team can run one lab behind its identity provider, and `make start`
  shows it working with the dev IdP on :8804 (alice and bob are operators,
  carol is a viewer, mallory isn't listed).
- The local experience is unchanged: no sign-in, every control available.
- Not yet: auditing what people do in the lab itself (version control
  covers file changes), persisting runs, and more than one workspace per
  lab. All three are in the threat model's residual risks.
