# 3. Local-first development and human-verifiable slices

Date: 2026-11-28 · Status: accepted

## Context

The project must be demonstrable without cloud spend, and each increment must
be checkable by a person without an LLM in the loop.

## Decision

- Every slice ships a demo that runs offline against the fake upstream (and,
  from slice 2, the Render simulator). Real upstreams are opt-in.
- `cmd/mcpprobe`, a small Go MCP client, is the primary manual verification
  tool. MCP Inspector is supported (`make inspect`) but optional because it
  requires Node.js 22+.
- Persistence starts with SQLite (pure Go, `modernc.org/sqlite`); Postgres is
  added only when deploying to Render. Kubernetes work uses `kind`.
- Each slice ends with a checklist in `docs/ROADMAP.md`.

## Consequences

- CI needs no secrets.
- Features that need a paid Render plan (audit-log API, OIDC) stay optional.
