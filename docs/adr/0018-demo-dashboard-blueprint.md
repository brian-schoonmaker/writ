# 18. One demo command, a single-tenant dashboard, and a free Render Blueprint

Date: 2026-11-29 · Status: accepted

> **Updated by [ADR 0027](0027-the-lab-shows-writ.md):** `make demo` and the
> Render Blueprint are gone; the lab replaced them. The dashboard stays.

## Context

Writ's pieces (identity, policy, approvals, audit, the report, rotating
credentials) were each validated in their own slice. Someone evaluating it
needs to see them together in a few minutes, a team needs one place to look,
and a public URL helps people try it without installing anything.

## Decision

- **`make demo`** (`scripts/demo.sh`) tells the story in seven acts against
  the offline Docker servers: scoped tokens, policy decisions, SSO approval
  from a notification link, the audit log, the least-privilege report, a
  short-lived key dying, and the dashboard. In a terminal it pauses between
  acts and lets you approve in your browser; otherwise it runs straight
  through, and slice 14's validation runs it that way and checks every act.
- **A dashboard** at `/dashboard` on the approvals site, for one gateway:
  call, denial, and human-approval counts for the last 24 hours; pending
  approvals; the 20 most recent calls; the least-privilege report with its
  suggestions; and the upstream credential's source, fingerprint, and expiry
  (never the credential). Only the upstream's approvers may view it,
  decided by policy (`data.writ.dashboard.decision`, reusing
  `data.writ.approvers`), and a policy without that rule shows it to nobody.
  It's server-rendered, with no scripts, under the site's existing CSP. It
  exists only on a site the gateway serves itself, which has the audit log
  and tokens. The cluster approvals site (ADR 0015) doesn't, and
  multi-gateway views are the commercial edition's (ADR 0004).
- **A Render Blueprint** (`render.yaml`) deploys the offline demo on one free
  web service. The gateway starts the Render simulator as a stdio child
  process (`-upstream-preset=render -upstream-cmd=rendersim`, with
  `RENDERSIM_STDIO=1` passed on by `-upstream-env`), because free instances can't receive private-network
  traffic and Render doesn't interpolate `dockerCommand`. The policy bundle
  is built into the image (`/opt/writ/policy`), since there's no bundle
  server. The admin API listens on the container's loopback only.
- **The Blueprint deliberately doesn't use a real Render API key.** It
  allows anonymous calls, which is fine for simulated data. A public gateway
  holding a real key needs identity enforced and a private way to issue
  tokens (the admin API), and Render's free tier offers no private access.
  That setup is documented, not automated.

## Consequences

- One command shows the product end to end, and CI proves it keeps working.
- The Blueprint is checked offline: a test validates `render.yaml` (one
  free Docker web service, a plain argument list for `dockerCommand`, no
  keys in the file), and the validation script boots the exact command in
  the real image. It hasn't been deployed from CI, since that needs an
  account.
- Changing the Blueprint deployment's policy means rebuilding the image.
- The dashboard counts the last 24 hours by scanning the audit log; fine for
  one gateway, and a time index can come later.
