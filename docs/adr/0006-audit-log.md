# 6. Audit log: fail-closed, redacted, outcome-only

Date: 2026-11-28 · Status: accepted

> **Updated by [ADR 0022](0022-admin-token.md):** the admin listener needs a token.

## Context

Every later control in Writ (policy, approval, least-privilege analysis)
depends on a trustworthy record of what agents did. Audit logs are also where
secrets leak: tool arguments carry env var values and tokens, and tool
results carry customer data. SOC 2 and ISO 27001 expect completeness (no
unlogged access) and protection of the log itself.

## Decision

- **Where:** a receiving middleware on the gateway's MCP server wraps every
  `tools/call`, including calls to tools that don't exist. Probing for
  unknown tools is itself worth recording.
- **Fail closed:** the event is written *before* the call is forwarded. If
  that write fails, the agent gets a tool error and the upstream never sees
  the call. If the audit file can't be opened at startup, the gateway doesn't
  start. A failure to record the *outcome* after the call is logged, because
  the call has already happened.
- **Redaction:** arguments are redacted before storage. Values under keys that
  look sensitive (`password`, `secret`, `token`, `apiKey`, `authorization`,
  `credential`, `privateKey`, and `value` for key/value pairs such as Render's
  `envVars`) become `[REDACTED]`. Strings over 512 characters are truncated
  and argument blobs over 8 KiB are summarized. Invalid JSON is not stored.
- **Results are never stored**, only the outcome: `ok`, `tool_error`,
  `protocol_error`, `unavailable`, `unauthorized`, or `started` (forwarded
  but not finished). For an error, what kind it was is kept, but not what the
  upstream said ([ADR 0024](0024-secrets-stay-put.md)).
- **Storage:** SQLite (pure Go, WAL mode) in a file per gateway; in Docker, a
  named volume that survives restarts. (Later: each event is flushed to the disk
  before its call is forwarded, so a power cut doesn't lose it. That takes about
  half a millisecond a call on an SSD.)
- **Access:** a separate admin listener (`-admin-listen`) serves
  `GET /audit/events`, published on the host's loopback only. It gains
  authentication with agent identity ([ADR 0010](0010-agent-identity.md)). `writ audit tail` reads it,
  or reads a local file with `-db`.

## Consequences

- An agent can't act through Writ without leaving a record.
- An audit outage is a Writ outage for writes *and* reads. That is the
  intended trade-off for a security control; operators see it immediately.
- Redaction is key-based. A secret passed under an innocuous key name (for
  example in a SQL string) is stored. (Later: values that look like secrets are
  redacted too, [ADR 0034](0034-only-its-own-records.md).) Per-upstream redaction rules can come
  with the Render profile.
- The log is not yet tamper-evident; hash chaining came with
  [ADR 0019](0019-hardening.md).
- One SQLite writer per gateway. Multi-replica gateways need a shared store
  (such as Postgres).
