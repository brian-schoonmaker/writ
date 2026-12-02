# Slice 19: Decide by hand, compare setups, edit policy settings

**Status:** done · **Cost:** offline, no Docker (needs Node 22.12+) · **Script:** [`scripts/validate/slice-19.sh`](../../scripts/validate/slice-19.sh)

## Goal

Three ways to explore Writ in the lab console:

- **Be the approver.** When a scenario reaches a call that needs a human,
  the run pauses and you decide, as anyone. The approver policy decides
  whether you may.
- **Compare setups.** Run one scenario against several setups and see the
  steps where they behave differently.
- **See the policy settings.** Every setting is shown next to its default,
  with what this setup changed.

## What shipped

| Piece | Where | Why it matters |
|---|---|---|
| `human` step | `internal/lab` (`HumanInbox`) | Pauses until a person decides the waiting call. Anyone the approver policy refuses is told why, and the step keeps waiting. It's an error on the command line (`writ scenario run`), never a hang. |
| Decisions API | `POST /api/v1/runs/{id}/decisions`; `human` server-sent event; `human` on `GET /runs/{id}` | The console shows what's waiting (who wants to call what, on which target, and why it needs a person) and sends decisions. A refusal comes back as `accepted: false` with the policy's reasons. |
| Decision panel | run page | Decide as anyone (bob, alice, mallory, or any email), with a comment. Refusals stay on screen. |
| Compare | `/compare?scenario=…&runs=…` | Runs one scenario against up to 8 setups and gives a table of steps by setup, with differing rows marked. The URL holds the runs, so a comparison can be shared or reloaded. |
| Policy editor | setup page | General settings and each upstream's mode, protected environments and action, approval timeout, environments, and approvers. Each is shown next to its default, with a "changed" marker and Reset. Setting a value back to its default removes the override. The raw JSON moved to *Advanced*. |
| Concurrency | `labapi` | Up to 8 runs at once (a comparison starts one per setup), and 30 minutes per run (people take time). |

```
call (waits) ─▶ human step ── HumanInbox ◀── POST /runs/{id}/decisions {approve, by, comment}
                    │              │
                    │              └─ approver policy: refused → {accepted:false, refused:[why]}, keep waiting
                    └─ SSE "human" {prompt, approval{tool, agent, onBehalfOf, resources, reasons}} ─▶ console panel
```

## Validate automatically

```sh
cd ~/repos/writ
nvm use
make validate SLICE=19
```

Expected: `All 21 checks passed.`

## Validate by hand

```sh
cd ~/repos/writ && nvm use && make lab
```

Open <http://localhost:8799>.

### 1. Be the approver

1. **Scenarios → New scenario.** Name it `by-hand` and pick the setup
   `render-prod-approval`.
2. Step 1: As agent `deploy-bot`, Tool `trigger_deploy`, Arguments
   `{"serviceId": "srv-sim-prod-api"}`. Under Expect, set Waits for
   approval to `yes`.
3. Click **+ A person decides (in the console)**. Set the question to
   `Ship v2 to production?`. Under Expect, set Outcome `ok` and
   Approved/denied by `bob@example.com`.
4. Click **Save**, then **▶ Run**.

The run pauses with a yellow panel: *deploy-bot (for alice) wants to call
`trigger_deploy` on api-production in evm-sim-production*, and why it needs a
person.

- Decide as `mallory@example.net` and click **Approve**: *may not decide
  this: … is not an approver*.
- Decide as `alice@example.com`: refused by the *two-person rule*, because
  the deploy is on her behalf.
- Decide as `bob@example.com` and click **Approve**: the panel goes away, the
  run passes, and the step's path shows **approved by bob@example.com** and
  **sealed #1**, with both refusals listed.

The same thing over curl:

```sh
API=http://localhost:8799/api/v1
ID=$(curl -s -X POST $API/runs -H 'Content-Type: application/json' -d '{"scenario":"by-hand"}' | jq -r .id)
sleep 1; curl -s $API/runs/$ID | jq '.human | {prompt, tool: .approval.tool, onBehalfOf: .approval.onBehalfOf}'
curl -s -X POST $API/runs/$ID/decisions -H 'Content-Type: application/json' -d '{"approve":true,"by":"alice@example.com"}' | jq
curl -s -X POST $API/runs/$ID/decisions -H 'Content-Type: application/json' -d '{"approve":true,"by":"bob@example.com"}' | jq
sleep 1; curl -s $API/runs/$ID | jq '.result | {passed, approver: .steps[1].call.approver}'
```

Expected: the prompt, then `accepted: false` with the two-person rule, then
`accepted: true`, then `passed: true` with bob as the approver.

### 2. Compare setups

Open `scoped-tokens` and click **Compare setups**. Leave `render-dev` and
`render-read-only` checked, uncheck the rest, and click **▶ Compare 2
setups**.

Expected: *3 of 4 steps behave differently*. Two kinds of difference show
up:

- **Setup differences:** `docs-bot` isn't an agent in `render-read-only`, so
  its steps can't run there.
- **Policy differences:** deploy-bot's staging deploy is `allow → ok` in one
  setup and `deny → denied: upstream "render" is read-only` in the other.

The production deploy is denied in both, for different reasons, so it isn't
marked. Reload the page: the URL holds the comparison.

### 3. See and change policy settings

Open **Setups → render-read-only**. In *Upstream "render"*, **Mode** is
highlighted as changed (*default: readwrite*). Click **Reset**: the
highlight goes and the override is removed. Set **In protected
environments** to *ask a human*, and open **Advanced** to see the change as
JSON and the effective settings. Don't save. Or save and restore with
`git checkout scenarios/`.

### 4. Clean up

Press Ctrl-C, then:

```sh
rm -f scenarios/by-hand.yaml && git checkout scenarios/ && git status --short scenarios/
```
