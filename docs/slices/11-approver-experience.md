# Slice 11: The approver experience

**Status:** done · **Cost:** offline · **Script:** [`scripts/validate/slice-11.sh`](../../scripts/validate/slice-11.sh)

## Goal

The people who approve risky agent actions shouldn't need a shell on the
gateway host or access to a Kubernetes cluster. When an agent's call needs
approval, approvers get a message with a link, sign in with their company
SSO, and approve or deny in a browser. Policy decides who may approve, and
the audit log records their verified identity.

## What shipped

| Piece | Where | Why it matters |
|---|---|---|
| Approvals site | `internal/approvalweb`, `-approvals-listen` | Pending and recent requests; a page per request at a shareable `/r/<id>` link; approve or deny with a comment. |
| SSO sign-in | `internal/oidc` | OpenID Connect with PKCE, state, and nonce; verified-email ID tokens; works with Google, Okta, Entra ID, or Dex. |
| Approver policy | `policies/writ/approvals.rego`, `data.writ.approvers` | Who may approve each upstream (emails or `@domain`); a two-person rule (nobody approves calls made on their behalf); nobody approves when unconfigured. |
| Notifications | `internal/notify`, `-approvals-webhook-env` | A Slack-compatible message with the link when a call starts waiting, and another when it's decided. Never blocks a call. |
| Dev stand-ins | `cmd/writ-dev` (`idp`, `inbox`) | Offline OIDC provider (click a user to sign in) and webhook inbox, so everything runs locally. **Not for production.** |
| Kubernetes policy | `WritPolicy.spec.approvers` | Same approver lists from the cluster policy. |
| Decision record | [ADR 0014](../adr/0014-approver-experience.md) | Why SSO plus policy, the security measures, and what's left for 11b. |

```
agent ── trigger_deploy (production) ──▶ gateway: policy says "approve" ── waits
                                           │
                                           ├─▶ webhook (Slack): "Approval needed … <link>"
                                           │
approver ── opens link ──▶ approvals site ─┼─▶ not signed in? SSO (OIDC + PKCE) and back
                                           ├─▶ policy: is bob an approver? not the requester?
                                           └─▶ Approve ─▶ call proceeds; audit: approver bob@example.com
```

`make start` runs the Render gateway with the site on
<http://localhost:8795>, the dev IdP on <http://localhost:8796>, and the
inbox on <http://localhost:8797>. The demo approvers for Render are alice and
bob; mallory can sign in but isn't an approver.

## Validate automatically

```sh
cd ~/repos/writ
make validate SLICE=11
```

Expected: `All 43 checks passed.` The script signs in as each person with
curl, exactly as a browser would.

## Validate by hand (in your browser)

Run the commands from `~/repos/writ`. Each block is safe to paste as-is.

### 1. Start the servers and require approval for production

```sh
make build && make start
jq '.upstreams.render.protected_action = "approve" | .upstreams.render.approval_timeout_seconds = 300' policies/writ/data.json > /tmp/data.json && cp /tmp/data.json policies/writ/data.json
```

The running gateways pick up the policy change within a few seconds.

### 2. Signed out, the site sends you to SSO

```sh
curl -s -o /dev/null -w '%{http_code} %{redirect_url}\n' http://localhost:8795/
```

Expected: `302 http://localhost:8795/login?next=%2F`.

### 3. An agent asks to deploy production, and waits

In a second terminal (it waits up to 5 minutes):

```sh
cd ~/repos/writ
TOKEN=$(./bin/writ token issue -url http://localhost:9791 -agent deploy-bot -for alice -task 'ship v2' -scope render:destructive -q)
./bin/mcpprobe -timeout 300s -url http://localhost:8791/mcp -token "$TOKEN" call trigger_deploy '{"serviceId":"srv-sim-prod-api"}'
```

### 4. The Slack stand-in gets a link

Open <http://localhost:8797>, or:

```sh
curl -s http://localhost:8797/messages | jq -r '.messages[-1].text'
```

Expected: `:lock: *Approval needed:* deploy-bot (for alice) wants to run `trigger_deploy` on render`,
the reason (protected environment "production"), and
`<http://localhost:8795/r/apr-…|Review request apr-…>`. Copy that
`http://localhost:8795/r/apr-…` link.

### 5. Open the link as someone who can't approve

Open the link in your browser. You land on the dev IdP's "Sign in as" page.
Pick **mallory@example.net**. You come back to the request, which says
*mallory@example.net is not an approver for "render"*, with no buttons.

Click **Sign out**, open the link again, and pick **alice@example.com**:
*can't approve a call the agent made on their behalf (two-person rule)*.

### 6. Approve as bob

Sign out, open the link again, and pick **bob@example.com**. You see the
tool, the agent acting for alice, the reason, the target, and the arguments.
Type a comment and click **Approve**.

Expected: the page shows **approved**, decided by
`bob@example.com (signed in)`. In the second terminal the agent's call
finishes with the new deploy (`dep-sim-prod-api-…`, status `created`). The inbox shows
`*Approved* by bob@example.com`.

### 7. See who approved in the audit log

```sh
./bin/writ audit tail -url http://localhost:9791 -n 3
```

Expected: the `trigger_deploy` row has outcome `ok` and detail
`approved by bob@example.com (apr-…)`.

### 8. Clean up

```sh
git checkout policies/writ/data.json
rm -f /tmp/data.json
make stop
```

## Using a real identity provider

Register an OAuth web client with redirect URI
`https://<approvals host>/callback`, then run the gateway with:

```sh
WRIT_OIDC_CLIENT_SECRET=… writ serve … \
  -approvals-listen=:8795 -approvals-url=https://<approvals host> \
  -oidc-issuer=https://accounts.google.com -oidc-client-id=<client id> \
  -approvals-webhook-env=SLACK_WEBHOOK_URL
```

and list approvers in policy (`data.writ.approvers`, or
`WritPolicy.spec.approvers` on Kubernetes).

## Troubleshooting

- **"Sign-in unavailable":** the gateway can't reach the issuer. In Docker it
  uses `-oidc-backchannel=http://idp:8796`, because `localhost` inside the
  container isn't your machine.
- **No buttons on the request:** the page says why: you're not listed in
  `approvers` for that upstream, or the agent acts on your behalf.
- **Signed out after `make restart`:** expected; sessions are signed with a
  per-process key.
