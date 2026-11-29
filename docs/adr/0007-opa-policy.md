# 7. Policy with OPA: embedded engine, production-style bundle delivery

Date: 2026-11-28 · Status: accepted · Supersedes the CEL plan in the original roadmap

## Context

Writ needs a policy engine that decides, per tool call, whether to forward
it. Requirements:

- Expressive enough for per-upstream modes now, resource rules (slice 5), and
  approvals (slice 6).
- Policies testable on their own, in CI.
- **Identical behavior in development, CI, and production.** No dev-only
  policy path that production doesn't exercise.
- Fail closed: no policy, no traffic; evaluation errors deny.

Options: CEL (`cel-go`), OPA/Rego as an embedded library, OPA as a separate
server (sidecar or central), or a custom rule format.

## Decision

**OPA, embedded via its Go SDK, configured with standard OPA configuration,
loading policies as OPA bundles.**

- The gateway asks `data.writ.authz.decision` for every call, with input
  `{upstream, tool: {name, class}, args, client, session}`, and expects
  `{allow, reasons}`. Anything else is a denial.
- `-policy-config` takes a standard OPA config file. The same format names a
  development bundle server (Docker), a local file (`file://`), or production
  S3/OCI/HTTPS with credentials and decision logs. `${VAR}` references are
  expanded from the environment; unset variables stop startup.
- Policies live in `policies/` as Rego with Rego unit tests. `writ policy`
  runs them (`test`), packages them (`build`), serves them for development
  (`serve`), and answers what-if questions (`eval`), without the OPA CLI.
- In Docker, `writ policy serve` serves `policies/` as a bundle with ETags and
  rebuilds on every poll, so edits apply within about two seconds. A broken
  edit is rejected and the last good bundle stays in force, which is also how
  OPA treats a bad bundle from a production service.
- The gateway doesn't start until a bundle is active. Each audit event records
  the decision ID and bundle revision, matching OPA's decision logs.
- Tool classes (read / write / destructive / unknown) come from each adapter's
  `Profile`. The generic profile reads MCP annotations and treats unannotated
  tools as unknown; the Render profile corrects Render's hints where they're
  wrong. The default policy denies unknown classes.

Why embedded rather than a sidecar: same binary and same config format
everywhere, no extra network hop per tool call, no second process to keep in
sync. The `policy.Engine` interface leaves room for a remote OPA later.

Why OPA over CEL: OPA is the policy engine platform teams already run (CNCF
graduated, Gatekeeper), has bundle distribution, decision logs, and a test
runner built in, and keeps policy out of the gateway's code.

## Consequences

- One policy delivery path everywhere: what you test locally is how
  production receives policy.
- The binary grows by OPA's footprint (roughly 15–20 MB) and many indirect
  dependencies.
- Contributors need some Rego; the default policy and its tests are the
  reference.
- Policy changes ship like code: reviewed, tested in CI (`go test` runs the
  Rego tests), built into a bundle, and published.
