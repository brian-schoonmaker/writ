# Slice 15: Hardening

**Status:** done · **Cost:** offline

## Goal

Make the audit log trustworthy after an incident, make every call
traceable, and write down what Writ defends against.

## What shipped

| Piece | Where | Why it matters |
|---|---|---|
| Hash-chained, signed audit log | `internal/audit/chain.go` | Each finished call is sealed with a sequence number, the previous hash, its own hash, and an Ed25519 signature. Changed, removed, or re-signed events are detected. |
| `writ audit verify` | `cmd/writ/audit.go` | Offline on a copy (`-db -public-key`), or by asking the gateway (`-url`). It names each problem and exits 1. |
| Published head | gateway log, `GET /audit/head` | `seq:hash` logged every minute. Kept elsewhere, it catches deleted newest events (`-head`). |
| Signing key apart from the log | `-audit-key` | Rewriting the chain needs the key, so keep it on another volume. |
| OpenTelemetry traces | `internal/telemetry`, `-otel-endpoint` | One trace per call: resolve, policy, approval, upstream (with `traceparent`). Linked to the audit event both ways, with no arguments in spans. |
| Jaeger | `docker-compose.yml` | `make start` runs it. The UI is at <http://localhost:16686>. |
| Threat model | [docs/threat-model.md](../threat-model.md) | Assets, attackers, STRIDE threats and mitigations per component, residual risks. |
| Decision record | [ADR 0019](../adr/0019-hardening.md) | Why seal at finish, why signatures, and the limits. |

```
event n:  hash_n = sha256(hash_{n-1} ‖ json(seq, id, time, agent, tool, args, outcome, decision, approver, trace_id, …))
          sig_n  = Ed25519(audit key, hash_n)
edit any field → hash mismatch · delete a row → seq gap · recompute hashes → bad signature · cut the tail → misses the saved head
```

## Automated tests

`internal/audit`, `internal/telemetry`, and `TestAuditTailAndVerify` in `cmd/writ`: `make test`. Traces in a real Jaeger: `make test-compose`.

## Validate by hand

Run these from `~/repos/writ`.

### 1. Start the servers and make some calls

```sh
make build && make start
./bin/mcpprobe -url http://localhost:8791/mcp call list_services > /dev/null
./bin/mcpprobe -url http://localhost:8791/mcp call trigger_deploy '{"serviceId":"srv-sim-staging-api"}' | jq -r '.[0].text' | head -c 80; echo
./bin/mcpprobe -url http://localhost:8791/mcp call trigger_deploy '{"serviceId":"srv-sim-prod-api"}' | jq -r '.[0].text' | head -c 80; echo
```

Expected: a deploy ID, then `writ: denied by policy: … protected environment "production"`.

### 2. Verify the log

```sh
./bin/writ audit verify -url http://localhost:9791
curl -s -H "Authorization: Bearer $(cat .writ/admin-token)" http://localhost:9791/audit/head | jq
./bin/writ audit tail -url http://localhost:9791 -n 3 -json | jq -c '{seq, tool, outcome, traceId}'
```

Expected: `OK: N events sealed, chain intact, signatures valid.`, the head,
and the last three calls, each with a `seq` and a `traceId`.

### 3. Verify independently, on a copy

```sh
mkdir -p .writ/audit-check
docker compose cp gateway-render:/data/audit.db .writ/audit-check/audit.db
curl -s -H "Authorization: Bearer $(cat .writ/admin-token)" http://localhost:9791/audit/public-key > .writ/audit-check/audit.pub
./bin/writ audit verify -db .writ/audit-check/audit.db -public-key .writ/audit-check/audit.pub
```

Expected: the same `OK` line. The copy is opened read-only.

If `docker compose cp` copies the file mid-write, the copy may lack recent
calls (they're in the WAL file). That's fine for this check.

### 4. Tamper with it

Disguise the denied production deploy as a staging one, in the copy:

```sh
SEQ=$(sqlite3 .writ/audit-check/audit.db "SELECT seq FROM events WHERE tool='trigger_deploy' AND outcome='denied' ORDER BY seq DESC LIMIT 1")
sqlite3 .writ/audit-check/audit.db "UPDATE events SET args='{\"serviceId\":\"srv-sim-staging-api\"}' WHERE seq=$SEQ"
./bin/writ audit verify -db .writ/audit-check/audit.db -public-key .writ/audit-check/audit.pub; echo "exit $?"
```

Expected: `FAILED: 1 problem(s)`, `seq N (event M): changed: contents don't
match the hash recorded when the call finished`, `exit 1`.

Delete an event instead:

```sh
docker compose cp gateway-render:/data/audit.db .writ/audit-check/audit.db
sqlite3 .writ/audit-check/audit.db "DELETE FROM events WHERE seq=2"
./bin/writ audit verify -db .writ/audit-check/audit.db -public-key .writ/audit-check/audit.pub | head -2
```

Expected: `missing: expected seq 2 next, found 3: 1 event(s) removed`.

### 5. See a call's trace

```sh
T=$(./bin/writ audit tail -url http://localhost:9791 -n 1 -json | jq -r .traceId)
sleep 6; curl -s "http://localhost:16686/api/traces/$T" | jq -r '.data[0].spans | sort_by(.startTime)[] | .operationName'
echo "http://localhost:16686/trace/$T"
```

Expected: `tools/call trigger_deploy`, `writ.resolve`, `HTTP POST rendersim:8091`,
`writ.policy`, and (for an allowed call) `upstream tools/call …`. Open the
printed URL to see the timing and the `writ.*` attributes: decision, bundle
revision, audit event ID, and outcome. Jaeger lists the service as
`writ-render`.

### 6. Read the threat model

Open [docs/threat-model.md](../threat-model.md).

### 7. Clean up

```sh
rm -rf .writ/audit-check
make stop
```
