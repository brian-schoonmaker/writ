# Slice 14: Demo, dashboard, and Render Blueprint

**Status:** done · **Cost:** offline (Render deploy: free account, optional)

## Goal

See all of Writ in a few minutes, give a team one page to watch, and make a
public demo URL possible on a free Render account.

## What shipped

| Piece | Where | Why it matters |
|---|---|---|
| `make demo` | `scripts/demo.sh` | Seven acts: tokens, policy, SSO approval, audit, least-privilege report, short-lived keys, dashboard. Pauses in a terminal; CI runs it straight through. |
| Dashboard | approvals site `/dashboard` | 24-hour counts, pending approvals, recent calls, the report with suggestions, and the upstream credential (by fingerprint). Approvers only, by policy. |
| Viewer policy | `policies/writ/dashboard.rego` | Who sees the dashboard and approval requests. Reuses `data.writ.approvers`; no rule means no access. |
| Render Blueprint | `render.yaml` | One free Docker web service: the gateway with the simulator inside it, and the policy built into the image. |
| Bundled policy | `Dockerfile`, `deploy/opa/bundled.yaml` | `/opt/writ/policy` for deployments without a bundle server. |
| Simulator over stdio | `rendersim -stdio` / `RENDERSIM_STDIO=1` | Lets the gateway start the simulator itself (`-upstream-preset=render -upstream-cmd=rendersim -upstream-env=RENDERSIM_STDIO`). |
| Decision record | [ADR 0018](../adr/0018-demo-dashboard-blueprint.md) | Why one service, why no real key in the Blueprint. |

## Automated tests

`internal/approvalweb` (dashboard) and `tools/blueprint`: `make test`. The demo and the Blueprint's container: `make test-compose`.

## Validate by hand

Run these from `~/repos/writ`.

### 1. Watch the demo

```sh
make demo
```

Press Enter between acts. In act 3 it stops for you: open
<http://localhost:8797>, click the **Review request** link, and sign in. Try
**mallory@example.net** (not an approver) and **alice@example.com** (the
deploy is on her behalf) first, then **bob@example.com**, and click
**Approve**. The demo continues once the deploy goes through.

### 2. Open the dashboard

Open <http://localhost:8795/dashboard> in your browser (sign in as bob). You
should see the counts, the waiting approvals tile, the least-privilege
report (greedy-bot is over-privileged, with the command to fix it), the
upstream credential `env RENDER_API_KEY` with its fingerprint, and recent
calls with bob as approver. It refreshes every 5 seconds. Sign out and sign
in as mallory: *not an approver … can't view its dashboard*.

From the terminal:

```sh
curl -s -o /dev/null -w '%{http_code} %{redirect_url}\n' http://localhost:8795/dashboard
```

Expected: `302 http://localhost:8795/login?next=%2Fdashboard`.

### 3. Boot the Blueprint exactly as Render would

```sh
docker build -q -t writ:dev . > /dev/null
bash -c 'docker run -d --rm --name writ-blueprint -p 127.0.0.1:8800:10000 -e RENDERSIM_STDIO=1 writ:dev $(go run ./tools/blueprint render.yaml | jq -r ".services[0].dockerCommand")'
sleep 3; curl -s http://localhost:8800/healthz
./bin/mcpprobe -url http://localhost:8800/mcp call trigger_deploy '{"serviceId":"srv-sim-prod-api"}' 2>/dev/null | jq -r '.[0].text'
docker rm -f writ-blueprint
```

Expected: `ok`, then `writ: denied by policy: … is in protected environment "production" …`.

### 4. Clean up

```sh
make stop
```

## Deploy to Render (optional, free account)

1. Push this repository to your GitHub account (it can stay private).
2. In the Render Dashboard: **New → Blueprint**, pick the repository, and
   apply. Render builds the image and starts `writ-demo` on the free plan
   (it sleeps when idle; the first request wakes it).
3. Try it:

   ```sh
   ./bin/mcpprobe -url https://<your-service>.onrender.com/mcp list
   ./bin/mcpprobe -url https://<your-service>.onrender.com/mcp call trigger_deploy '{"serviceId":"srv-sim-prod-api"}'
   ```

The deployed demo uses simulated Render data and allows calls without a
token. **Don't put a real `RENDER_API_KEY` behind it.** A gateway with a
real key needs `-policy-config=/opt/writ/policy/opa.yaml`, which requires a
token, and a private way to reach the admin
API to issue tokens (for example a private service plus Render Shell, or
the Kubernetes deployment from slices 9 to 11b).
