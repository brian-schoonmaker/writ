# 5. Render tool catalog generated from source; offline simulator

Date: 2026-11-28 · Status: accepted

## Context

Writ's Render support has to be demonstrable without a Render account, in CI,
and by anyone who clones the repo. Policies written in later slices name
Render tools and their arguments (`trigger_deploy`, `serviceId`), so a fake
with invented tools would make those policies meaningless against the real
server.

Options for getting Render's real tool definitions:

1. **Call `tools/list` on `mcp.render.com`.** Needs a real API key; not
   reproducible in CI.
2. **Build and run `render-oss/render-mcp-server` locally, then call
   `tools/list`.** Exact, but executes third-party code on the developer's
   machine just to read metadata.
3. **Parse the server's Go source as data.** No credentials, nothing
   executed, pinned to a commit, diffable.
4. **Hand-write the definitions.** Drifts silently.

## Decision

Option 3. `tools/rendercatalog` walks the source with `go/ast` and extracts
each `mcp.NewTool(...)` call: name, description, annotations, and parameters.
`make render-catalog` downloads the `pkg` directory for a pinned commit
(`RENDER_MCP_COMMIT`) via the GitHub API and writes
`internal/render/catalog.json`, which is embedded in the binary.

Where Render builds tools through helpers the extractor can't evaluate (the
Workflows tools), the entry says `paramsResolved: false` and uses a permissive
schema, rather than guessing.

`internal/rendersim` serves the full catalog with Render's names, schemas, and
annotations, simulates the core tools over seeded data, and requires an API
key the way Render does.

Tools that nothing in the source uses are left out: Render doesn't serve them.
`TestLiveRender` compares the catalog with `mcp.render.com`, for anyone with a
key; on 2026-12-26 the two had the same 59 tools.

## Consequences

- The Render demo, CI, and the tests run offline.
- Upgrading is `make render-catalog RENDER_MCP_COMMIT=main` plus a reviewable
  diff. `internal/render` tests fail if tools that policies depend on change
  their names, hints, or required parameters.
- The catalog contains text from an Apache-2.0 project; attribution is in
  `NOTICE`.
- The simulator's behavior is approximate. It is for exercising Writ, not for
  testing Render.
