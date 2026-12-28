# 19. Tamper-evident audit log, OpenTelemetry traces, and a threat model

Date: 2026-11-29 · Status: accepted

## Context

The audit log (ADR 0006) is what you read after an incident. It was a plain
SQLite table, so anyone who could write the file could change or delete a
row and nobody would know. Separately, an operator debugging a slow or
denied call had logs and the audit log but no single view of where the time
went (policy, a resolver lookup, a wait for approval, the upstream). And the
security reasoning so far was spread across fourteen ADRs.

## Decision

- **Seal each event into a hash chain when the call finishes.** An event is
  written before the call is forwarded (still fail-closed) and changes once,
  when its outcome is known. At that point, in the same transaction, it gets:
  - the next sequence number (`seq`);
  - the previous sealed event's hash (`prev_hash`);
  - `hash = sha256(prev_hash ‖ JSON of every stored field)`;
  - an Ed25519 signature over the hash (`sig`).

  A sealed event is never updated again. Calls that never finished, because
  the gateway stopped, are sealed as `started` on the next start. (Later: only
  if they're signed as the gateway wrote them,
  [ADR 0034](0034-only-its-own-records.md).)
- **Why seal at finish rather than at insert:** the outcome, decision, and
  approver are the parts worth protecting, and they're only known at the
  end. A call still in progress is reported as open rather than hidden.
- **Signatures, with the key kept elsewhere.** A hash chain alone can be
  recomputed by anyone who edits the file. The signing key (`-audit-key`,
  created on first start, mode 0600) should live on a different volume or
  Secret than the log. It's separate from the token signing key, so the two
  can be rotated and protected independently.
- **Publishing the head.** Deleting the newest events leaves a valid,
  shorter chain. The gateway logs its head (`seq:hash`) every minute when it
  moves, and again on shutdown. `GET /audit/head` serves it too. Wherever a
  copy is kept, `writ audit verify -head` proves the chain still reaches it.
- **`writ audit verify`.** It checks the hash chain, the signatures, and
  optionally a saved head, and names each problem: changed, missing,
  signature, or truncated, with the event. It exits 1 on any problem. It has
  two modes:
  - `-db FILE -public-key KEY` works offline on a copy and opens the file
    read-only. This is the independent check, because a gateway can't vouch
    for itself.
  - `-url ADMIN` asks the gateway to check itself, for operators and
    monitoring.

  `writ audit tail -db` now also opens files read-only.
- **OpenTelemetry tracing, off by default.** It's on when
  `-otel-endpoint` or `$OTEL_EXPORTER_OTLP_ENDPOINT` is set, and exports over
  OTLP/HTTP, which works with any collector or vendor. A tools/call is one
  trace:
  - the call (a server span, joined to the agent's trace when it sends a W3C
    `traceparent`);
  - `writ.resolve`;
  - `writ.policy` (decision, decision ID, bundle revision);
  - `writ.approval` (request ID, status, approver);
  - `upstream tools/call` and its HTTP request, which passes `traceparent`
    to the upstream.

  The audit event stores the trace ID and the span stores the audit event's
  ID and seq, so either leads to the other. Spans carry names, decisions,
  and outcomes, never arguments or credentials, which stay in the redacted
  audit log. `make start` runs Jaeger (UI at http://localhost:16686), and
  the Docker Render gateway sends to it.
- **A threat model** ([docs/threat-model.md](../threat-model.md)) covers:
  - assets and attackers;
  - trust boundaries;
  - STRIDE threats and mitigations for each component, linked to the ADRs;
  - an honest list of residual risks.

## Consequences

- Editing, deleting, or reordering sealed events is detected and pinpointed.
  Rewriting the chain needs the audit signing key. Truncation is detected
  against any head kept outside the file.
- A compromised gateway process can still sign whatever it likes. Remote
  signing (KMS) and off-host audit shipping are the next steps, listed as
  residual risks.
- Sealing adds one read and one update per call, in the transaction that
  records the outcome, and serializes finishes. That's fine for one gateway's
  write rate. Verification reads the whole log.
- On Kubernetes the audit file is still in an `emptyDir`, so it
  doesn't outlive the pod (later: unless the `MCPUpstream` has `storage`). A PersistentVolume or audit export is needed for
  production, and the threat model says so.
- Adding OpenTelemetry pulled in newer go-openapi modules (indirect, through
  the Kubernetes libraries). Tests and kind validation cover them.
- govulncheck was considered for CI. Its released versions can't load
  Go 1.27 packages yet, so it waits. (Added later: `make vuln`.)
