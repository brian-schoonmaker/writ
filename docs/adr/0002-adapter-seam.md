# 2. Upstream adapters as a composable seam

Date: 2026-11-28 · Status: accepted · `Upstream` landed in slice 1 (`internal/upstream`); `Profile` and `CredentialSource` land in slices 2–4

## Context

Writ must demonstrate a first-class Render integration while staying usable in
front of any MCP server. Policy, approval, and audit logic must not know which
upstream they are protecting.

## Decision

The gateway core speaks only MCP. Everything upstream-specific lives behind
three interfaces:

```go
// Upstream connects to an MCP server (stdio or streamable HTTP).
type Upstream interface {
    Name() string
    Connect(ctx context.Context) (*mcp.ClientSession, error)
}

// Profile gives tools meaning for policy.
type Profile interface {
    Classify(t *mcp.Tool) ToolClass                        // Read | Write | Destructive | Unknown
    Resources(tool string, args map[string]any) []Resource // e.g. render:service/srv-123
}

// CredentialSource supplies the upstream secret; agents never see it.
type CredentialSource interface {
    Token(ctx context.Context) (string, error)
}
```

- The **generic adapter** derives `Classify` from MCP tool annotations. An
  unannotated tool is `Unknown`, which policy treats as at least `Write`.
  Annotations are hints from a possibly untrusted server, so operators can
  override any classification in config.
- The **Render adapter** is the generic streamable-HTTP `Upstream`, plus a
  hand-maintained Render `Profile` (for example `trigger_deploy` → Write on
  `serviceId`, `approve_blueprint` → Destructive), plus a Render
  `CredentialSource` (an API key now, a broker-minted short-lived credential later).
- A **Render simulator** serves recorded Render tool schemas offline so the
  Render demo runs in CI and without an account.

## Consequences

- Swapping Render for another MCP server is a config change, proven in slice 1
  (generic adapter first) and slice 8 (a second real upstream).
- Render profile data must be kept in sync with the upstream tool list. A test
  in slice 2 will fail when the live tool list contains tools the profile does
  not classify.
