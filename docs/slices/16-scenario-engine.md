# Slice 16: Scenario engine

**Status:** done · **Cost:** offline, no Docker · **Script:** [`scripts/validate/slice-16.sh`](../../scripts/validate/slice-16.sh)

## Goal

Make "try a setup, run a scenario, see what Writ does" a first-class,
repeatable thing. This slice is the foundation of the scenario lab: the
lab's API (slice 17) and React console (slices 18 and 19) run exactly this
engine and these files.

## What shipped

| Piece | Where | Why it matters |
|---|---|---|
| Setup and scenario files | `scenarios/`, [format](../../scenarios/README.md) | Versioned (`writ.dev/v1alpha1`), strictly parsed YAML: reviewable, shareable, CI-runnable. |
| Scenario engine | `internal/lab` | Runs steps (call, approve, deny, revoke, verifyAudit, tamper, wait) and checks each expectation: want vs. got. |
| Sandboxed gateways | `lab.Start` | One real gateway per run (identity, OPA, approvals, signed audit log, tracing), in-process, temporary directory, loopback ports. No Docker, and runs can go in parallel. |
| Shared request path | `Gateway.HTTPHandler` | `writ serve` and the sandboxes serve MCP through the same handler. |
| `writ scenario run` | `cmd/writ/scenario.go` | Human-readable or `-json` results; exits 1 on any failure. |
| Nine scenarios | `scenarios/*.yaml` | The demo's story and the threat model's guarantees, run by `go test` as regression tests. |
| Decision record | [ADR 0020](../adr/0020-scenario-lab.md) | Files as the source of truth, sandboxes, and the API-first React console. |

## Validate automatically

```sh
cd ~/repos/writ
make validate SLICE=16
```

Expected: `All 17 checks passed.` It takes about 15 seconds and needs no
Docker.

## Validate by hand

Run these from `~/repos/writ`.

### 1. Run every scenario

```sh
make build
./bin/writ scenario run scenarios/
```

Expected: nine `PASS` blocks, each step with `✓` and what happened (e.g.
`→ denied (deny)`, `→ refused: alice@example.com can't approve … (two-person rule)`),
then `9 of 9 scenarios passed.`

### 2. Look at one result as JSON

```sh
./bin/writ scenario run -json scenarios/02-sso-approval.yaml | jq '.steps[] | {name, status, outcome: .call.outcome, refused}'
./bin/writ scenario run -json scenarios/02-sso-approval.yaml | jq '.steps[3].call.event | {seq, agent, onBehalfOf, tool, outcome, approver, approvalId, policyRevision}'
```

Expected: the call waits, mallory and alice are refused with reasons, bob
approves, and the deploy's audit event is sealed (`seq`) and names bob.

### 3. Write your own

```sh
cat > scenarios/my-test.yaml <<'EOF'
apiVersion: writ.dev/v1alpha1
kind: Scenario
name: my-test
setup: setups/render-dev.yaml
steps:
  - call: {agent: greedy-bot, tool: trigger_deploy, args: {serviceId: srv-sim-prod-api}}
    expect: {outcome: ok}
EOF
./bin/writ scenario run scenarios/my-test.yaml; echo "exit $?"
```

Expected: `FAIL`, with `FAIL outcome: want "ok", got "denied"`, then
`exit 1`. Change `render-dev.yaml` to `render-prod-approval.yaml` (which has
no greedy-bot) and run it again to see a setup error naming the agent. Then
clean up:

```sh
rm scenarios/my-test.yaml
```

### 4. Change a setup and see the difference

Make a setup where production isn't protected, and run the approval
scenario against it:

```sh
cat > scenarios/setups/render-unprotected.yaml <<'EOF'
apiVersion: writ.dev/v1alpha1
kind: Setup
name: render-unprotected
upstream: {kind: render-sim}
policy:
  data:
    upstreams:
      render:
        protected_environments: []
agents:
  - {name: deploy-bot, onBehalfOf: alice, scopes: [render:destructive]}
EOF
sed 's#setups/render-prod-approval.yaml#setups/render-unprotected.yaml#' scenarios/02-sso-approval.yaml > scenarios/zz-unprotected.yaml
./bin/writ scenario run scenarios/zz-unprotected.yaml | head -4
rm scenarios/zz-unprotected.yaml scenarios/setups/render-unprotected.yaml
```

Expected: the first step fails with `waits for approval: want "true", got
"false"` and `policy decision: want "approve", got "allow"`: the deploy went
straight through. (Setting `protected_action` to anything but `approve`
denies instead, because unknown values fail closed.) Running one scenario
against two setups side by side is what the console's compare view will
automate.

## What's next

| Slice | Delivers |
|---|---|
| 17 | Lab API: `/api/v1` (OpenAPI), setups and scenarios CRUD over the files, runs with live server-sent events, per-step traces |
| 18 | React console: setups, scenario builder, run view (the request path per step) |
| 19 | Policy editor, approvals in place, compare view |
| 20 | Guided tour, docs, production packaging (OIDC sign-in for the API) |
