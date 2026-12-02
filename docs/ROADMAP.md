# Roadmap

Writ is built as a series of small vertical slices. Each slice ships something
runnable end to end and ends with a short checklist a human can verify in a few
minutes, without reading the code.

Cost tags: **offline** (no network, no accounts) · **free account** (free Render
or GitHub account) · **paid, optional** (needs a paid Render plan; never on the
critical path).

## Architecture

```
 AI agent (Claude Code, Cursor, a bot in a K8s pod)
        │  MCP, authenticated with a short-lived Writ token
        ▼
┌────────────────────── writ gateway ───────────────────────┐
│ identity → policy (OPA) → approval → audit → credentials  │
│                    │                                       │
│        Upstream adapter interface (swappable)              │
└──────┬──────────────────┬───────────────────┬─────────────┘
       ▼                  ▼                   ▼
  Render adapter     generic MCP         fake upstream
  (mcp.render.com)   (GitHub, fs, …)     (tests, CI, demos)
```

An adapter is three small pieces: an `Upstream` (how to connect), a `Profile`
(what each tool means: class and resources), and a `CredentialSource` (the
upstream secret, which the agent never sees). The generic adapter derives the
profile from MCP tool annotations and treats anything unannotated as
`Unknown` (fail closed). See [ADR 0002](adr/0002-adapter-seam.md).

## Slices

| # | Slice | Cost | Human validation |
|---|---|---|---|
| 0 ✅ | Skeleton: module, CI, lint, fake upstream, `mcpprobe` | offline | `make test` green; `make probe` lists 5 tools with expected hints |
| 1 ✅ | Pass-through proxy (generic adapter) | offline | Gateway on :8790 mirrors the upstream's tools exactly; calls, errors, and an upstream restart pass through |
| 2 ✅ | Render adapter + Render simulator | offline / free account | Agent with no key uses all 53 Render tools via the gateway (simulator offline; `make render-real` for mcp.render.com) |
| 3 ✅ | Audit log (`writ audit tail`) | offline | Every call recorded (incl. unknown tools) with client, session, redacted args, outcome; fail-closed; readable via curl and `writ audit tail` |
| 4 ✅ | Tool classes + policy (embedded OPA, bundles) | offline | Unclassified tools denied; switching Render to read-only in `policies/` denies `trigger_deploy` within ~2s, no restart |
| 5 ✅ | Resource-aware Rego policies (protected environments) | offline | Staging deploy allowed, production deploy denied with service + environment named; unknown targets denied; Rego tests |
| 6 ✅ | Human approval (`writ approve`, admin web page) | offline | Production deploy waits → approve → proceeds; deny shows approver + comment; timeout denies; audit records approver |
| 7 ✅ | Agent identity: short-lived Writ tokens (RFC 8693 delegation, scopes) | offline | Read-scoped token can't deploy; bad/foreign/revoked tokens → 401; session reuse → 403; audit shows `agent for person`; anonymous access is a policy switch |
| 8 ✅ | Second real upstream (official filesystem MCP server, stdio) | offline | Same policy, scopes, read-only mode, and audit with a config-only change (no Go code); server pinned via lockfile |
| 9 ✅ | K8s controller: `WritPolicy`, `MCPUpstream` CRDs | offline (kind) | `kubectl patch` a WritPolicy → gateway enforces it in ~2s; status shows Ready + revision; MCPUpstream → hardened gateway, garbage-collected on delete |
| 10 ✅ | K8s workload identity: ServiceAccount token → Writ token (RFC 8693) | offline (kind) | Secretless pod exchanges its projected token and calls a tool; wrong audience, no grant, or widened scope is refused |
| 11 ✅ | Approver experience: SSO approvals site, shareable links, Slack-compatible notifications, approver policy (two-person rule) | offline (dev IdP; real IdP/Slack optional) | An approver without host or cluster access signs in from a link and approves a waiting production deploy; audit shows their SSO identity |
| 11b ✅ | Approvals on Kubernetes: `AccessRequest` storage, one approvals site for the cluster, decisions enforced by the API server | offline (kind) | The site approves a call held by either of two gateway replicas; `kubectl` (even as admin) can't approve; a gateway restart cancels its waiting requests |
| 12 ✅ | Least-privilege report (local; org-wide analysis is commercial) | offline | `writ report`: "over-bot can use destructive tools but used only read in 14 days" with the command to narrow it; following it makes the report agree |
| 13 ✅ | Short-lived upstream credentials (token service or rotating file; Secret mounted as a file on Kubernetes) | offline | One agent session runs across several rotations; the first key is dead; revoking every key costs the agent nothing |
| 14 ✅ | `make demo`, single-tenant dashboard, Render Blueprint deploy | offline / free account | `make demo` tells the whole story; the dashboard shows one gateway to its approvers; `render.yaml` boots as written on one free web service |
| 15 ✅ | Hardening: OTel tracing, hash-chained signed audit log, threat model | offline | Tampering with the audit DB makes `writ audit verify` fail, naming the event; one trace per call (policy, approval, upstream) linked to its audit event |
| 16 ✅ | Scenario engine: setup and scenario files, sandboxed gateways, `writ scenario run` | offline | `writ scenario run scenarios/` passes 9 scenarios (each guarantee as a regression test); a wrong expectation fails naming want vs. got |
| 17 ✅ | Lab API: `/api/v1` (OpenAPI), setups and scenarios over the files, live runs (SSE), per-step traces | offline | curl creates a setup, runs a scenario, and streams its steps; the result matches the CLI's |
| 18 ✅ | Lab console (React + TypeScript, embedded): setups, scenario builder, run view | offline | In a browser, build and run a scenario; each step shows the request path (identity, policy, approval, upstream, audit) |
| 19 ✅ | Lab console: policy editor, approvals in place, compare setups | offline | Compare one scenario across two setups and see exactly which steps change |
| 20 ✅ | Lab: guided tour, docs, production packaging (OIDC sign-in for the API) | offline | A newcomer completes the tour unaided; the API refuses unauthenticated requests when deployed |

All slices ship in this Apache-2.0 repository. Organization-level features
(hosted control plane, dashboard SSO, org-wide analysis, compliance reports)
belong to the commercial edition; see [ADR 0004](adr/0004-open-core-licensing.md).

Slice 13's open question, answered: Render's documentation describes
creating API keys only in the Dashboard, so Writ rotates credentials from a
token service or a rotating file instead (ADR 0017).

## Per-slice docs and validation

Each slice has:

- `docs/slices/NN-name.md`: goal, what shipped, and copy-pasteable manual
  validation steps (template: [slices/TEMPLATE.md](slices/TEMPLATE.md)).
- `scripts/validate/slice-NN.sh`: the same checks, automated. Run with
  `make validate SLICE=N`, or `make validate-all`. CI runs them too.

| Slice | Doc | Script |
|---|---|---|
| 0 | [00-skeleton.md](slices/00-skeleton.md) | [slice-00.sh](../scripts/validate/slice-00.sh) |
| 1 | [01-pass-through-proxy.md](slices/01-pass-through-proxy.md) | [slice-01.sh](../scripts/validate/slice-01.sh) |
| 2 | [02-render-adapter.md](slices/02-render-adapter.md) | [slice-02.sh](../scripts/validate/slice-02.sh) |
| 3 | [03-audit-log.md](slices/03-audit-log.md) | [slice-03.sh](../scripts/validate/slice-03.sh) |
| 4 | [04-policy.md](slices/04-policy.md) | [slice-04.sh](../scripts/validate/slice-04.sh) |
| 5 | [05-resource-policy.md](slices/05-resource-policy.md) | [slice-05.sh](../scripts/validate/slice-05.sh) |
| 6 | [06-approval.md](slices/06-approval.md) | [slice-06.sh](../scripts/validate/slice-06.sh) |
| 7 | [07-agent-identity.md](slices/07-agent-identity.md) | [slice-07.sh](../scripts/validate/slice-07.sh) |
| 8 | [08-second-upstream.md](slices/08-second-upstream.md) | [slice-08.sh](../scripts/validate/slice-08.sh) |
| 9 | [09-kubernetes-controller.md](slices/09-kubernetes-controller.md) | [slice-09.sh](../scripts/validate/slice-09.sh) |
| 10 | [10-workload-identity.md](slices/10-workload-identity.md) | [slice-10.sh](../scripts/validate/slice-10.sh) |
| 11 | [11-approver-experience.md](slices/11-approver-experience.md) | [slice-11.sh](../scripts/validate/slice-11.sh) |
| 11b | [11b-kubernetes-approvals.md](slices/11b-kubernetes-approvals.md) | [slice-11b.sh](../scripts/validate/slice-11b.sh) |
| 12 | [12-least-privilege-report.md](slices/12-least-privilege-report.md) | [slice-12.sh](../scripts/validate/slice-12.sh) |
| 13 | [13-short-lived-credentials.md](slices/13-short-lived-credentials.md) | [slice-13.sh](../scripts/validate/slice-13.sh) |
| 14 | [14-demo-dashboard-blueprint.md](slices/14-demo-dashboard-blueprint.md) | [slice-14.sh](../scripts/validate/slice-14.sh) |
