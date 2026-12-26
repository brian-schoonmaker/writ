# 9. Human approval: policy asks, the call waits, approvers use the admin plane

Date: 2026-11-28 · Status: accepted

> **Updated by [ADR 0022](0022-admin-token.md):** the admin API needs a token, its web page and
> `X-Writ-Approval` header are gone, the approver policy applies to it, and an
> approved call is checked again before it is forwarded.

## Context

Some agent actions are fine *if a person agrees*: deploying production during
business hours, rotating a secret. A flat deny pushes people to loosen policy;
a flat allow defeats it. The approval must be tied to the exact call, visible
in the audit trail, and impossible for the agent (or a web page) to grant
itself.

## Decision

- **Policy decides when approval is needed.** The decision can be
  `{"allow": false, "require_approval": true, "reasons": [...],
  "approval_timeout_seconds": N}`. A denial always wins over an approval
  request: approvers are only asked about calls that are otherwise allowed.
  The default policy keeps protected environments on `deny`; setting
  `protected_action: "approve"` per upstream turns denials into requests.
- **The call waits.** The gateway creates a request (redacted args, resolved
  resources, reasons, client, session) and blocks the tool call until it is
  approved, denied, or expires. Expiry and an agent hanging up both resolve
  the request, so a late approval can't apply to a call that already ended.
  The timeout comes from policy, else `-approval-timeout` (2m), capped by
  `-approval-max-timeout` (1h).
- **Approvers use the admin plane only:** `writ approvals`, `writ approve`,
  `writ deny`, or the web page at the admin listener's `/`. The agent-facing
  MCP endpoint has no way to resolve a request. Without an admin listener,
  calls that need approval are denied.
- **No forged approvals.** Approve/deny requires a JSON body and the
  `X-Writ-Approval` header. Browsers can't send either cross-site without a
  CORS preflight, which the admin API never grants, so a malicious page
  can't approve through an approver's browser. The page also sends
  `X-Frame-Options: DENY` and a restrictive CSP.
- **Audited.** The call's audit event records the approval ID and approver.
  Denials and timeouts are `denied`, with the approver's comment or the
  timeout as the reason.
- Pending requests live in memory: they belong to in-flight calls, which end
  if the gateway stops.

## Consequences

- Agents block while waiting; MCP clients with short tool timeouts may give
  up first (recorded as `canceled`).
- The approver's name is self-asserted until [ADR 0014](0014-approver-experience.md) adds identity to the
  admin plane. The admin API is published on localhost only.
- One gateway's approvals are resolved at that gateway's admin API. A shared
  approval queue across replicas is future work.
