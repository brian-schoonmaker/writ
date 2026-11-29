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
│ identity → policy (CEL) → approval → audit → credentials  │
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
| 0 | Skeleton: module, CI, lint, fake upstream, `mcpprobe` | offline | `make test` green; `make probe` lists 5 tools with expected hints |
| 1 | Pass-through proxy (generic adapter) | offline | `mcpprobe` against the gateway shows the fake upstream's tools; calls round-trip |
| 2 | Render adapter + Render simulator | offline / free account | Simulator: Render tool names served offline. Real: `list_services` via the gateway, no key in the agent config |
| 3 | Audit log (`writ audit tail`) | offline | Three calls produce three accurate, redacted entries |
| 4 | Tool classes + static policy | offline | In read-only mode `trigger_deploy` is denied with a reason the agent repeats |
| 5 | Resource-aware CEL policies | offline | Staging deploy allowed, prod denied; table-driven tests |
| 6 | Human approval (`writ approve`, minimal web UI) | offline | Prod deploy blocks → approve → proceeds; audit records approver |
| 7 | Agent identity: short-lived Writ tokens | offline | Expired/revoked tokens rejected; audit shows agent + on-behalf-of |
| 8 | Second real upstream (filesystem or GitHub MCP) | offline / free account | Same policy and audit, config-only change |
| 9 | K8s controller: `MCPUpstream`, `WritPolicy` CRDs | offline (kind) | `kubectl apply` a policy → next call obeys it; status conditions |
| 10 | K8s: `AccessRequest` approvals + ServiceAccount token exchange (RFC 8693) | offline (kind) | Secretless pod gets a token; `kubectl` approval unblocks a call |
| 11 | Least-privilege report (local; org-wide analysis is commercial) | offline | Report: "agent X can write, only read in 14 days" + suggested policy |
| 12 | Short-lived upstream credentials | free account (OIDC: paid, optional) | Rotation happens; old credential dies; agent unaffected |
| 13 | `make demo`, single-tenant dashboard, Render Blueprint deploy | offline / free account | One command runs the scripted demo; optional public URL |
| 14 | Hardening: OTel, hash-chained audit, threat model | offline | Tampering with the audit DB makes `writ audit verify` fail |

All slices ship in this Apache-2.0 repository. Organization-level features
(hosted control plane, dashboard SSO, org-wide analysis, compliance reports)
belong to the commercial edition; see [ADR 0004](adr/0004-open-core-licensing.md).

Open question for slice 12: whether Render's API can mint API keys
programmatically. Confirm before designing that slice.

## Slice 0 checklist

- [ ] `make test` passes.
- [ ] `make lint` reports 0 issues.
- [ ] `make probe` prints five tools. `list_items` and `get_item` are read-only,
      `create_item` is non-destructive, `delete_item` is destructive, and
      `reset_store` has no annotations at all.
- [ ] `./bin/mcpprobe -cmd ./bin/fakemcp call get_item '{"id":"nope"}'` prints a
      "not found" tool error and exits non-zero.
- [ ] `make start` prints `waiting for http://localhost:8090/mcp ok`, and
      `make status` shows `writ-fakemcp-1` up on port 8090.
- [ ] Follow [curl.md](curl.md) steps 1–2, then:
      - `create_item` with `{"name":"gamma"}` returns a new item ID.
      - `list_items` includes `gamma`, and so does
        `./bin/mcpprobe -url http://localhost:8090/mcp call list_items`
        (state is shared across sessions and clients).
      - `get_item` with `{"id":"nope"}` returns `"isError": true`.
      - Any call with `-H "Mcp-Session-Id: bogus"` returns HTTP 404.
- [ ] `make stop` removes the container; `curl -s -o /dev/null -w '%{http_code}' http://localhost:8090/mcp`
      then prints `000` (nothing listening).

Every slice that adds or changes an HTTP endpoint includes the curl
commands for it in its checklist.
