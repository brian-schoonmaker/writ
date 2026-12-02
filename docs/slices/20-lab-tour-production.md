# Slice 20: Guided tour, docs, and a lab teams can share

**Status:** done · **Cost:** offline (Docker for the team-mode checks; Node 22.12+) · **Script:** [`scripts/validate/slice-20.sh`](../../scripts/validate/slice-20.sh)

## Goal

Someone new should understand Writ in five minutes without reading
anything, and a team should be able to run the lab behind its identity
provider.

## What shipped

| Piece | Where | Why it matters |
|---|---|---|
| Guided tour | console **Tour** (`/tour/1`…`/tour/7`), `src/lib/tour.ts` | Seven stops, each run for real: what Writ does, scoped tokens, asking a human, you as the approver, the tamper-evident audit log, comparing policies, making your own. It's data-driven, so a stop is one entry, and a test checks each stop only uses examples that exist. |
| First-visit banner | Scenarios page | Points newcomers at the tour, and stays away once dismissed. |
| Sign-in | `writ lab -oidc-issuer … -public-url …`, `internal/labapi/auth.go` | OIDC with PKCE and signed session cookies. Without sign-in, the lab refuses to listen beyond loopback. |
| Lab policy | `policies/writ/lab.rego` (+ tests), `data.writ.lab_access` | Viewers may view; operators may also edit, run, and decide. The policy is built in, or comes from your bundle (`-policy-config`). |
| Per-route actions | `labapi` routes, `GET /api/v1/me` | 401 when signed out (with where to sign in), 403 with reasons when refused. Decisions are made as yourself. |
| Console, signed in | account menu, controls by permission, "Decide as" fixed to you | Viewers see no Run, Save, or New. A 401 sends you to sign in and back. |
| Team mode in Docker | `docker-compose.yml` service `lab` on :8804 | The image's example workspace, signing in through the dev IdP: alice and bob (operators), carol (viewer), mallory (not listed). |
| Docs | [docs/lab.md](../lab.md) (with screenshots), [ADR 0021](../adr/0021-lab-sign-in.md), the threat model's lab section | What the lab is, how to run it for a team, and what it doesn't do yet. |

## Validate automatically

```sh
cd ~/repos/writ
nvm use
make validate SLICE=20
```

Expected: `All 31 checks passed.` It starts the Docker servers, which
include the team-mode lab.

## Validate by hand

### 1. The tour

```sh
cd ~/repos/writ && nvm use && make lab
```

Open <http://localhost:8799>. The Scenarios page offers the tour; or open
**Tour**. At each stop, click the ▶ button and check the *Look for* list.
At stop 4 you're the approver: try `mallory@example.net` and
`alice@example.com`, then `bob@example.com`.

### 2. The lab as a team runs it

```sh
make start         # in another terminal (Ctrl-C the local lab first if you like)
```

Open <http://localhost:8804>. You're sent to the dev IdP:

- **carol@example.com:** the scenarios are there, but no Run, New, or Save
  (the corner says *viewer*).
- **Sign out**, then **mallory@example.net:** *mallory@example.net isn't a
  lab viewer or operator*.
- **bob@example.com:** everything works. Open **Tour → 4 Be the approver**
  and start the deploy. **Decide as** says bob and can't be changed. Approve,
  and the run passes with *approved by bob@example.com*.

From the terminal:

```sh
curl -s http://localhost:8804/api/v1/me | jq
curl -s -o /dev/null -w '%{http_code}\n' http://localhost:8804/api/v1/scenarios
./bin/writ lab -listen 0.0.0.0:8799; echo "exit $?"
```

Expected: `"mode": "oidc"` with no user, then `401`, then a refusal to
listen beyond loopback without `-oidc-issuer`.

### 3. Who may use the lab is policy

```sh
go run ./cmd/writ policy test 2>&1 | grep lab_test
jq .lab_access policies/writ/data.json
```

### 4. Clean up

```sh
make stop
```
