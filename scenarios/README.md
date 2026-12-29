# Scenarios

Each file here is a **scenario**: steps an agent (and its approvers) take
against a gateway, with what each step should produce. Each scenario names a
**setup** in `setups/`, which declares the gateway. Run them all:

```sh
make build
./bin/writ scenario run scenarios/
```

Each run starts its own sandboxed gateway (no Docker, nothing shared), so
the scenarios are also regression tests: `go test ./internal/lab/` runs every
file here. `make lab` serves them over an HTTP API, and the
lab's web console edits and runs the same files. Saving there
keeps a file's comments and layout, except blank lines.

| Scenario | Setup | Shows |
|---|---|---|
| `01-scoped-tokens` | render-dev | Tokens and policy limit each agent; production is protected |
| `02-sso-approval` | render-prod-approval | A production deploy waits; non-approvers and the requester can't approve; bob can |
| `03-approval-denied` | render-prod-approval | A denial reaches the agent with who and why |
| `04-approval-expires` | render-approval-expires | Nobody answers: the call is denied |
| `05-audit-tamper` | render-dev | Edited and deleted audit events fail verification |
| `06-revoked-token` | render-dev | A revoked token stops working at once |
| `07-read-only-mode` | render-read-only | Read-only mode beats destructive scopes |
| `08-tokens-required` | render-tokens-required | No token, no access |
| `09-unclassified-tools` | fake-dev | Tools Writ can't classify are denied |
| `10-untargeted-changes` | render-dev | Destructive tools that name no service are denied |
| `11-revoked-while-waiting` | render-prod-approval | Approving a call whose token was revoked doesn't bring it back |
| `12-tool-scopes` | render-tool-scopes | A token for a few tools, in one environment |

## Setup

```yaml
apiVersion: writ.dev/v1alpha1
kind: Setup
name: render-prod-approval          # lowercase, digits, dashes
description: Production deploys wait for a human.
upstream:
  kind: render-sim                  # or fake, server, url (below)
policy:
  data:                             # merged over policies/writ/data.json
    upstreams:
      render:
        protected_action: approve   # objects merge; other values replace; null removes
agents:
  - name: deploy-bot
    onBehalfOf: alice
    task: ship v2
    scopes: [render:destructive]
    ttl: 15m
approvals:
  timeout: 2m                       # when policy doesn't say
  maxTimeout: 1h                    # caps every wait
```

Upstreams:

| `kind` | Is | Also needs |
|---|---|---|
| `render-sim` | The Render simulator (called `render` in scopes and policy) | |
| `fake` | A generic fake server | |
| `server` | A real MCP server from the `-servers` file ([lab docs](../docs/lab.md#testing-your-own-mcp-servers)) | `name`: which one |
| `url` | Any streamable HTTP MCP server | `url`, and optionally `name` for scopes and policy (default `upstream`) |

[`servers.yaml`](servers.yaml) lists a real server to try, `memory`, which the
`memory` setup uses. No scenario here uses it, so running them all needs no
network.

Any upstream can also have `toolClasses`, which says what tools do (`read`,
`write`, or `destructive`) by name, over what the server says. Tools nobody
describes are denied.

Real servers (`server`, `url`) are read-only unless the setup sets
`policy.data.upstreams.<name>.mode: readwrite`. On any upstream,
`approval_classes: [write, destructive]` makes those calls wait for one of its
`approvers`.

## Scenario

```yaml
apiVersion: writ.dev/v1alpha1
kind: Scenario
name: sso-approval
setup: setups/render-prod-approval.yaml   # relative to this file
steps:
  - name: deploy to production
    call: {agent: deploy-bot, tool: trigger_deploy, args: {serviceId: srv-sim-prod-api}}
    expect: {waits: true, decision: approve}
  - approve: {by: alice@example.com}
    expect: {refused: true, refusedContains: two-person rule}
  - approve: {by: bob@example.com, comment: looks good}
    expect: {outcome: ok, approver: bob@example.com}
  - verifyAudit: {}
    expect: {auditOk: true}
```

Each step has exactly one action:

| Action | Does | Useful expectations |
|---|---|---|
| `call: {agent, tool, args}` | Calls a tool as the agent (no `agent`: anonymous) | `outcome`, `decision`, `waits`, `textContains`, `approver` |
| `approve` / `deny: {by, comment, step}` | Decides the waiting call (`step` names it; default: the latest), with the approver policy applied | `refused`, `refusedContains`, and the call's `outcome`, `approver`, `textContains` |
| `revoke: {agent}` | Revokes the agent's token | (later calls expect `outcome: rejected`) |
| `verifyAudit: {}` | Verifies the hash chain and signatures | `auditOk`, `problem` (changed, missing, signature, truncated, unverified) |
| `tamper: {seq, set \| delete}` | Edits or deletes a sealed audit event in the file | (then `verifyAudit`) |
| `wait: 2s` | Waits | |
| `human: {prompt, step, timeout, ifWaiting}` | Pauses until a person decides the waiting call in the lab console, with the approver policy applied (refused people are told why; it keeps waiting). If the approval times out first, the step fails, unless it expects an `outcome`. With `ifWaiting: true`, nothing is checked and the step passes when no call is waiting. Lab only: on the command line, a call that waits for a person is an error. | `outcome`, `approver`, `textContains` |

Outcomes are the audit log's: `ok`, `denied`, `tool_error`,
`protocol_error`, `unavailable`, `unauthorized`, plus `rejected` when the
gateway refused the token outright. Decisions are the policy's: `allow`,
`deny`, `approve`.

A call that waits for a human completes its step once it's waiting, unless
the step expects how it ends (`outcome`, `textContains`, `approver`, or
`waits: false`). Then the step waits until the call is decided or times out.
