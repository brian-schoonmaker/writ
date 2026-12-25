# 22. An admin token, and approvals that hold

Date: 2026-12-25 · Status: accepted

## Context

A security review before publishing Writ found that the parts around policy
could be used to get past it:

- The admin API trusted whoever could connect. On a shared machine that is
  any local process. It is also any web page: DNS rebinding makes a page
  same-origin with `localhost:9791`, so the CSRF headers of ADR 0009 and 0010
  didn't stop it. From there it could mint a token for any agent, or approve
  a call under any name.
- An approved call ran on the decision made before the wait, up to an hour
  old. Revoking the agent's token or changing the policy meanwhile did
  nothing.
- The gateway decided on its own reading of a call's arguments but forwarded
  the original bytes. JSON leaves duplicate keys open, so an upstream could
  read a different target than policy did.
- Destructive Render tools that name no service (Blueprints, workflows)
  skipped the protected-environment rule, which looks at the target.
- Approvers saw redacted arguments with no sign that anything was left out.

## Decision

- **Every admin request needs a token**, compared in constant time. `writ
  serve` takes it from `$WRIT_ADMIN_TOKEN` (removed from its environment, so
  an upstream child process doesn't inherit it) or from a file it creates
  with mode 0600. Only `/healthz` and the public JWKS are open.
- **Browsers are refused**: a request with `Origin` or `Sec-Fetch-Site` gets
  a 403. The admin web page and the CSRF headers are gone.
- **The approver policy applies to the admin API** too. The name is still
  only claimed there, so a gateway with an approvals site doesn't take
  decisions from the admin API at all.
- **An approved call is checked again** just before it is forwarded: the
  token is still valid, the target is looked up again without the cache, and
  policy still gives an answer the approval covers. A denial, or new reasons
  to ask, stops the call.
- **The upstream gets what policy saw**: arguments are decoded strictly
  (duplicate keys, including ones that differ only in case, are refused) and
  forwarded re-encoded.
- **A destructive Render call with no service is an unknown target**, which
  policy denies.
- **Approvers are told what is hidden**: the request lists each redacted
  value, shows invisible characters as escapes, and arguments too long to
  show in full can't be put up for approval.

## Consequences

- Scripts that call the admin API need the token. The CLI finds
  `.writ/admin-token` by itself.
- A process running as the gateway's own user can still read the token file.
  Run the gateway as its own user where that matters.
- Agents can't use Render's Blueprint and workflow tools in destructive ways
  until Writ can tell which services they touch.
- An approval can be wasted: policy changed while someone was deciding. The
  agent is told why and can ask again.
