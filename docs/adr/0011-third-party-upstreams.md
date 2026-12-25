# 11. Running third-party MCP servers behind Writ

Date: 2026-11-28 · Status: accepted

## Context

Slice 8 proves the adapter seam with a server Writ didn't write: the official
reference filesystem server (`@modelcontextprotocol/server-filesystem`), a
Node.js stdio server. Running someone else's server inside the gateway's
trust boundary is a supply-chain decision as much as an integration one.

## Decision

- **Config only.** The server is wired with the generic stdio adapter
  (`writ serve -upstream-cmd …`) and the generic annotation profile. No Writ
  code knows it exists. Its 16 tools publish MCP annotations, so they classify
  without overrides (10 read, 3 write, 3 destructive).
- **Its own image per server runtime.** The `fs-gateway` target
  in `Dockerfile` installs the server into a pinned `node:22.23.4-alpine`
  image, next to `writ` built from source. The core `writ:dev` image stays distroless and
  Node-free.
- **Pinned and script-free.** `package.json` pins the server's exact version
  (2.3.0, chosen to be at least two weeks old); `package-lock.json` pins every
  transitive dependency (9 packages); the image installs with
  `npm ci --ignore-scripts --omit=dev`. Upgrading is a reviewed lockfile diff.
- **Least privilege at both layers.** The server runs as the `node` user and
  may only touch `/sandbox` (its own allow-list); Writ's policy, scopes,
  approvals, and audit apply in front of it. A path escape attempt is refused
  by the server and recorded by Writ as a `tool_error`.
- **Separate trust domains.** Each gateway has its own audience
  (`writ:files`), signing key, and audit log; tokens and audit trails don't
  cross gateways.

## Consequences

- A new MCP server is a Compose service (or a Kubernetes Deployment later),
  not a code change, as long as it publishes annotations. One without them
  gets every tool classified `unknown`, which the default policy denies;
  per-tool class overrides from config are future work.
- Each server runtime (Node, Python, …) needs its own gateway image.
- Key-based redaction stores file contents passed as `content`; a per-upstream
  redaction list would address that for servers whose arguments are data.
