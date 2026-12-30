# Security controls, SOC 2, and ISO 27001

How Writ's controls relate to two frameworks customers ask about. It's meant to
save time when you prepare your own evidence.

**Writ is not certified, and using it doesn't make you compliant.** Nobody
independent has reviewed this mapping. An auditor looks at how your organization
runs the control, and the last column says what that leaves to you.

References are to the SOC 2 Trust Services Criteria (Common Criteria) and to Annex
A of ISO/IEC 27001:2022.

| Control | SOC 2 | ISO 27001 | What Writ does | Evidence | Left to you |
|---|---|---|---|---|---|
| Each agent has its own identity | CC6.1 | A.5.16 | Every token names an agent and the person it acts for | `writ token list` | Say who may issue tokens, and keep `allow_anonymous` off |
| Credentials are short-lived and protected | CC6.1 | A.5.17, A.8.5 | Tokens last 15 minutes by default and 24 hours at most. The server's credential stays in the gateway and can be rotated without a restart | The audit log's token IDs, `GET /credentials` | Rotate the server's credential, and guard the admin token |
| Access is granted, narrowed, and removed | CC6.2, CC6.3 | A.5.15, A.5.18 | Scopes for each server, and kind of tool or single tool. Revoking takes effect on the next call | `writ report` compares what was granted with what was used | Review the report on a schedule, and keep a record that you did |
| Risky actions need a second person | CC6.3 | A.5.3, A.8.2 | Approval by someone the policy names, who can't be the person the agent acts for | The approver on each audit event | Choose the approvers, and what needs them |
| Changes to production are controlled | CC8.1 | A.8.32 | Destructive calls in protected environments are refused, or wait for approval | Audit events with their target and decision | Your change process for people, who don't go through Writ |
| Changes by a supplier are reviewed | CC8.1, CC9.2 | A.5.22 | A tool the server adds or changes is held until an operator accepts it | `tools.json` has who accepted each tool and when | Look at the change before accepting it |
| Policy changes are reviewed | CC8.1 | A.8.9 | Policy is code with tests, and each decision records the version used | Git history, the policy revision on each event, `writ policy replay` for what a change would have done | Require review on the policy's repository |
| Activity is logged completely | CC7.2 | A.8.15 | A call that can't be recorded isn't forwarded | `writ audit tail` | Retention: Writ keeps everything and deletes nothing |
| Logs are protected from change | CC7.2, CC7.3 | A.8.15, A.5.28 | A signed hash chain | `writ audit verify` | Keep the signing key and the chain's latest position away from the log |
| Unusual activity can be noticed | CC7.2 | A.8.16 | Denials, errors, and traces are recorded | The dashboard, OpenTelemetry | Alerting: Writ has none of its own |
| Sensitive data is kept out of logs | CC6.1, CC6.7 | A.8.11 | Arguments that look like secrets are redacted, and results are never stored | Any audit event | Redaction goes by field name, so check what your tools send |
| Traffic is encrypted | CC6.7 | A.8.24 | Not by Writ, which serves plain HTTP | | Put TLS in front of it ([how](operations.md#a-minimal-gateway)) |

Gaps that matter most in a review: the admin token is one shared secret that
doesn't say which operator used it, and there is no alerting. The
[threat model](threat-model.md#residual-risks) lists the rest.
