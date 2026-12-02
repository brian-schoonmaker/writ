# Slice 17: Lab API

**Status:** done · **Cost:** offline, no Docker · **Script:** [`scripts/validate/slice-17.sh`](../../scripts/validate/slice-17.sh)

## Goal

An HTTP API over the scenario engine (slice 16), so a web console (slice 18)
and scripts can create, validate, and run setups and scenarios, follow runs
live, and see each call's path through Writ.

## What shipped

| Piece | Where | Why it matters |
|---|---|---|
| `writ lab` / `make lab` | `cmd/writ/lab.go` | Serves the API on `127.0.0.1:8799` over a workspace (default `./scenarios`). It refuses non-loopback addresses unless sign-in is on (slice 20). |
| `/api/v1` | `internal/labapi` | Setups and scenarios (list, get with YAML, put, delete), validate, upstream tool catalogs, policy defaults and preview, runs, traces. |
| OpenAPI 3.1 | `internal/labapi/openapi.yaml`, served at `/api/v1/openapi.yaml` | A test fails if a route is missing from the document, or the document lists one that isn't served. |
| Files stay the source of truth | `lab.Workspace` | Writes are atomic and keep field order. Existing files keep their names; new ones are `<name>.yaml`. Setups in use can't be deleted. |
| Live runs | `POST /runs`, `GET /runs/{id}/events` | Runs happen in the background, at most 4 at once, and the last 100 are kept. Server-sent events deliver each step as it finishes, then the result. Late subscribers get a replay. |
| Compare building block | `POST /runs` with `setup` / `setupSpec` | Run any scenario, saved or unsaved, against any setup, saved or unsaved. |
| Per-call traces | `lab.SpanRecorder` | Each call's spans (resolve, policy, approval, upstream, HTTP) are attached to its result and served at `/traces/{id}`, with no Jaeger needed. |
| Browser protections | `labapi.guard` | Loopback `Host` only (no DNS rebinding). Writes must be JSON (no cross-site form posts), and any `Origin` must be the API's own. |

## Validate automatically

```sh
cd ~/repos/writ
make validate SLICE=17
```

Expected: `All 31 checks passed.` It takes a few seconds and needs no
Docker.

## Validate by hand

In one terminal, from `~/repos/writ`:

```sh
make lab
```

It serves the repository's `scenarios/`. Edits through the API change those
files, so use `git status` and `git checkout scenarios/` afterwards. To work
on a copy instead:
`cp -R scenarios /tmp/ws && ./bin/writ lab -dir /tmp/ws`.

In another terminal:

### 1. Look around

```sh
API=http://localhost:8799/api/v1
curl -s $API/health | jq
curl -s $API/scenarios | jq -r '.items[] | "\(.scenario.name)\t\(.setupName)\t\(.file)"'
curl -s $API/upstreams/render-sim/tools | jq -r '.tools[] | "\(.class)\t\(.name)"' | sort | head
curl -s $API/openapi.yaml | head -20
```

Expected: `"ok": true`, nine scenarios with their setups, Render's tools by
class, and the start of the OpenAPI document. Open <http://localhost:8799>
for links.

### 2. Run a scenario and watch it

```sh
ID=$(curl -s -X POST $API/runs -H 'Content-Type: application/json' -d '{"scenario":"sso-approval"}' | jq -r .id)
curl -sN $API/runs/$ID/events | grep '^event'
curl -s $API/runs/$ID | jq '.steps[] | {name, status, outcome: .call.outcome, refused}'
curl -s $API/runs/$ID | jq -r '.steps[3].call.spans[] | "\(.durationMs)ms\t\(.name)"'
```

Expected: five `event: step` lines and `event: done`. Mallory and alice are
refused with reasons, and bob approves. The trace shows the call,
`writ.resolve`, `writ.policy`, `writ.approval` (most of the time, waiting
for bob), and the upstream call.

### 3. Make a setup and a scenario

```sh
curl -s -X PUT $API/setups/render-unprotected -H 'Content-Type: application/json' -d '{
  "apiVersion":"writ.dev/v1alpha1","kind":"Setup","name":"render-unprotected",
  "upstream":{"kind":"render-sim"},
  "policy":{"data":{"upstreams":{"render":{"protected_environments":[]}}}},
  "agents":[{"name":"deploy-bot","onBehalfOf":"alice","scopes":["render:destructive"]}]}' | jq -r .yaml
curl -s -X PUT $API/scenarios/prod-deploy -H 'Content-Type: application/json' -d '{
  "apiVersion":"writ.dev/v1alpha1","kind":"Scenario","name":"prod-deploy","setup":"render-unprotected",
  "steps":[{"call":{"agent":"deploy-bot","tool":"trigger_deploy","args":{"serviceId":"srv-sim-prod-api"}}}]}' | jq -r .file
cat scenarios/setups/render-unprotected.yaml
```

Expected: the setup's YAML (readable, `apiVersion` first), then
`prod-deploy.yaml`. The file is on disk too, so `writ scenario run` can run
it.

### 4. Compare setups

```sh
for s in render-dev render-unprotected render-prod-approval; do
  ID=$(curl -s -X POST $API/runs -H 'Content-Type: application/json' -d "{\"scenario\":\"prod-deploy\",\"setup\":\"$s\"}" | jq -r .id)
  curl -sN $API/runs/$ID/events > /dev/null
  printf '%-22s %s\n' $s "$(curl -s $API/runs/$ID | jq -r '.result.steps[0].call | "\(.decision) → \(.outcome)"')"
done
```

Expected:

```
render-dev             deny → denied
render-unprotected     allow → ok
render-prod-approval   approve → waiting
```

### 5. See what it refuses

```sh
curl -s -o /dev/null -w '%{http_code}\n' -H 'Host: evil.example' $API/health
curl -s -o /dev/null -w '%{http_code}\n' -X PUT -d x=1 $API/setups/x
curl -s -X DELETE $API/setups/render-dev | jq -r .error
curl -s -X POST $API/validate -H 'Content-Type: application/json' -d '{"yaml":"kind: Scenario\nname: x"}' | jq
```

Expected: `403`, then `415`, then `setup "render-dev" is used by …`, then
`ok: false` with the problems.

### 6. Clean up

Press Ctrl-C in the lab terminal, then:

```sh
rm -f scenarios/prod-deploy.yaml scenarios/setups/render-unprotected.yaml
git status --short scenarios/
```
