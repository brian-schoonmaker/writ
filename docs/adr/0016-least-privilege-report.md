# 16. Least-privilege report: granted vs. used, from the audit log

Date: 2026-11-29 · Status: accepted

> **Updated by [ADR 0038](0038-tool-and-environment-scopes.md):** it also understands scopes for
> tools and environments, and lists the scopes for only the tools an agent used.

## Context

Scopes are only as tight as whoever issued them. Agents are usually given
more than they need (`render:destructive` "just in case"), and nobody goes
back to check. Writ already records every call with the agent, tool class,
and outcome, and knows every token's scopes, so it can answer "what does
this agent actually need?" from evidence.

## Decision

- **`internal/privilege.Analyze`** is a pure function over audit events and
  tokens for one upstream and a time window (default 14 days). Per agent:
  - **granted** is the highest level its tokens allow on the upstream
    (`read` < `write` < `destructive`; `*` and `<upstream>:*` count as
    destructive, as in policy);
  - **used** is the highest class of a call that policy let through.
    Denied calls never count as use.
- **What counts as granted** is what the agent can still do: tokens neither
  revoked nor expired. That way, following a suggestion (issue a narrower
  token, revoke the old one) clears it. Kubernetes workloads are the
  exception: exchanged tokens last minutes but the `serviceAccountGrants`
  entry stands, so any token they got in the window counts.
- **Verdicts:** `over-privileged` (used less than granted), `unused` (no
  successful calls), `needs-review` (denied calls its scopes didn't allow),
  `right-sized`, `inactive` (no current access).
- **Suggestions are concrete and only ever narrow:**
  - a `writ token issue … -scope <upstream>:<used>` command plus the
    tokens to revoke, or an `MCPUpstream` `serviceAccountGrants` patch for
    workloads;
  - `writ token revoke …` for unused access;
  - policy: `allow_anonymous: false` if any call had no token, and
    `mode: readonly` for an upstream where nothing wrote in the window.
  Writ never suggests more access: a `needs-review` agent gets an
  explanation, and a human decides.
- **Served on the admin API** (`GET /report/privileges?since=14d`, local
  only) and printed by `writ report` (table and suggestions, or `-json`).
  It reads the audit log oldest-first in pages (`audit.Each`).

## Consequences

- Scope tightening is driven by evidence, and each suggestion is something
  to run or apply.
- The window matters: rare-but-legitimate work (a monthly migration) looks
  unused in 14 days. The report shows the window, and `-since` widens it.
- It covers one gateway. Combining many gateways and teams (and trends over
  time) isn't built.
- The report reads the whole audit log; an index on time can come later if
  logs grow large.
