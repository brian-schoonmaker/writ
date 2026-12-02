# Slice 18: Lab console

**Status:** done · **Cost:** offline, no Docker (needs Node 22.12+) · **Script:** [`scripts/validate/slice-18.sh`](../../scripts/validate/slice-18.sh)

## Goal

A working front end for the scenario lab: browse, build, edit, and run
scenarios and setups in a browser, and see exactly what Writ did with every
call.

## What shipped

| Piece | Where | Why it matters |
|---|---|---|
| Console app | `web/lab` (React 19, TypeScript strict, React Router, TanStack Query, Vite) | A real app that's easy to extend: pages in `src/pages`, components in `src/components`, and logic in `src/lib`, kept pure and unit-tested. |
| Typed API client | `src/api/client.ts`, `src/api/schema.d.ts` (`npm run gen:api`) | Types come from `internal/labapi/openapi.yaml`, and validation fails if they drift. |
| Scenarios | list, ▶ Run, builder | The builder offers the setup's agents, the upstream's tools grouped by class, argument templates from each tool's schema, the expectations that apply to each step kind, live validation, and save (to the file) or run unsaved edits. |
| Run view | `/runs/{id}` | Steps stream in live. Each call shows its path (identity, target, policy, approval, upstream, audit) with reasons, approvers, the audit seq, and a trace waterfall. Failed expectations show want vs. got. |
| Setups | list, editor | Agents, approval timeouts, and policy settings: quick controls for the common switches, JSON for anything else, and the effective settings merged live. |
| Embedded | `internal/labui` | `writ lab` serves the built console at `/` with a strict CSP (no inline scripts, no framing). Without a build it says how to make one, and the API still works. |
| Builds | `make lab`, `make lab-ui`, `make lab-dev`; Dockerfile Node stage | One binary, no Node at runtime. The build isn't committed. |
| Tests | Vitest (12), Playwright (5) | The browser tests drive a real `writ lab`: run a scenario, build one, run unsaved edits, check validation, edit a setup. They also fail on any script error or CSP violation. |

```
web/lab/src/
├── api/        client.ts (typed fetch + server-sent events), schema.d.ts (generated)
├── lib/        pipeline.ts (a call's path through Writ), steps.ts — pure, unit-tested
├── components/ StepEditor, StepResultCard (path tiles, checks, trace), ui
└── pages/      Scenarios, ScenarioEditor, Setups, SetupEditor, Runs, Run
```

Decisions:

- **TypeScript 5.9.** TypeScript 7, the native compiler, doesn't expose the
  compiler API that openapi-typescript needs.
- **The build is generated, not committed.** CI and the Docker image build
  it. `go build` without it still works: the console page then tells you to
  run `make lab-ui`.
- **Accessible forms.** Labels point at their controls (`for`/`id`), with
  hints in `aria-describedby`. The browser tests find controls by label,
  which keeps that honest.

## Validate automatically

```sh
cd ~/repos/writ
nvm use            # Node 22 (.nvmrc); skip if node --version is already ≥ 22.12
make validate SLICE=18
```

Expected: `All 17 checks passed.` The first run also runs `npm ci`, and
`npx playwright install chromium` if Playwright asks for it.

## Validate by hand

### 1. Start it

```sh
cd ~/repos/writ && nvm use
make lab
```

Open <http://localhost:8799>. The lab edits the repository's `scenarios/`.
To experiment on a copy instead:
`cp -R scenarios /tmp/ws && ./bin/writ lab -dir /tmp/ws`.

### 2. Run a scenario

On **Scenarios**, click **▶ Run** next to `sso-approval`. Steps appear as
they finish:

- **Step 1:** the call waits. Its path shows **Policy: needs a human** and
  **Approval: waiting for an approver**.
- **Steps 2 and 3:** mallory is refused (not an approver) and alice is
  refused (two-person rule), with the policy's reasons.
- **Step 4:** bob approves. The path goes green from **Identity: deploy-bot
  for alice** through **Target: api-production in evm-sim-production** and
  **Approval: approved by bob@example.com** to **Audit: sealed #1**. Open
  **Trace** to see where the time went: most of it in `writ.approval`.
- **Step 5:** the audit log verifies.

Try `audit-tamper` too: you'll see the chain fail with **changed**, then
**missing**.

### 3. Build a scenario

**Scenarios → New scenario**:

1. Name it `my-first`, and pick the setup `render-dev`.
2. Step 1: As agent `docs-bot`, Tool `trigger_deploy` (under
   *destructive*), Arguments `{"serviceId": "srv-sim-staging-api"}`. Under
   Expect, set Outcome `denied` and Policy decision `deny`.
3. Click **+ Verify the audit log**, and set Audit verifies to `yes`.
4. Click **Save**. The page shows `my-first.yaml`, which is now a file in
   `scenarios/`.
5. Click **▶ Run**. It passes, and the path stops at **Policy: denied** with
   the reason `(it grants: render:read)`. **Upstream** says **not called**.

Now change Outcome to `ok` without saving and click **▶ Run (unsaved)**.
The run fails, and the step shows `outcome  ok  ✗ denied`.

### 4. Change a setup

**Setups → render-read-only**: set **render mode** to *read and write*. The
effective settings update as you type. Save, then run `read-only-mode`. It
now fails, because the deploy goes through. Set the mode back and save
again.

Try **Delete** on `render-dev`. It's refused, because scenarios use it.

### 5. Clean up

Press Ctrl-C in the lab terminal, then:

```sh
git status --short scenarios/      # your scenario and any edits
rm -f scenarios/my-first.yaml && git checkout scenarios/
```

### Developing the console

```sh
make lab            # terminal 1: the API on :8799
make lab-dev        # terminal 2: the console with hot reload on http://localhost:5173
cd web/lab && npm test && npx playwright test
```

After changing `internal/labapi/openapi.yaml`, run `npm run gen:api` in
`web/lab`.
