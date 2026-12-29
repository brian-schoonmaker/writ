# Changelog

What changed for people who run Writ. Versions follow
[semantic versioning](https://semver.org). Until 1.0, a new minor version (0.2)
may change flags and file formats, and says so here. A patch (0.1.1) doesn't,
unless a security fix needs it to; then it says what to do before you upgrade.

## Unreleased

- A token can be for one tool, such as `render/list_logs`, and any scope can be for one
  environment, such as `render:read@staging`. Existing scopes work as before.
  If you publish your own policy bundle, build it again with this version. Until then it
  denies calls that need the new scopes. On Kubernetes, apply the new
  `writ-controller.yaml` to use them in `serviceAccountGrants`.
- For Render, Writ now looks up what calls for logs, metrics, and databases touch, not
  only services. The audit log records it. The first of these calls for each target costs
  Render a request more.
- `writ report` lists scopes for only the tools each agent used. Its JSON has them in
  `toolScopes`, and `granted` can now be more than a class, such as `read, 2 tools`.

## 0.1.4

A security fix for approvals. Upgrade if people approve agents' calls.

**Before you upgrade:**

- Calls that need approval now need a token that names the person the agent acts for.
  Without one they're denied. Issue tokens with `-for`.
- On Kubernetes, apply the new `writ-controller.yaml` and `writ-approvals.yaml`, then
  add `onBehalfOf` to the `serviceAccountGrants` whose calls may need approval. Until
  then those calls are denied. Gateways restart, and one without `storage` loses its
  audit log then, so save what you need first. This gets the newest 1,000 calls:
  `kubectl exec deploy/writ-gw-<name> -- writ audit tail -db /data/audit.db -json -n 1000 > audit.jsonl`.
- If you publish your own policy bundle, build it again with this version. The new rule
  is in the policy.

**What changed:**

- The rule that the person an agent acts for can't approve its calls always applies.
  Before, a token that didn't name them skipped it, and tokens exchanged on Kubernetes
  couldn't name anyone. `writ policy eval` has `-for` to try it.
- On Kubernetes, an `MCPUpstream` that the `WritPolicy` doesn't list is no longer
  `Ready`, since every call to it is denied. Its status says what to add, and
  `kubectl get mcpupstreams` shows the reason.

## 0.1.3

Two security fixes for Kubernetes, and fixes for sign-in and the audit log. Upgrade
if you run Writ on Kubernetes.

**Before you upgrade**, on Kubernetes:

- Apply the new `writ-controller.yaml`, then `writ-approvals.yaml`. With only the new
  image, the controller doesn't start. If you set `-bundle-url` yourself, it has to
  start with `https://` now.
- Gateways restart once. One without `storage` loses its audit log then, as with any
  restart, so save what you need first. This gets the newest 1,000 calls:
  `kubectl exec deploy/writ-gw-<name> -- writ audit tail -db /data/audit.db -json -n 1000 > audit.jsonl`.
- Whoever creates an `MCPUpstream` with a Secret, or changes where the Secret is sent,
  needs `get` or `use` on that Secret. With GitOps, that's the tool. Existing ones keep
  working.
- The ConfigMaps called `writ-gw-<name>` are no longer used. You can delete them after
  the upgrade.

**What changed:**

- On Kubernetes, naming a Secret in an `MCPUpstream` needs access to that Secret.
  Before, anyone who could write an `MCPUpstream` could have a Secret of its namespace
  sent to a server of their own.
- On Kubernetes, gateways and the approvals site fetch the policy over HTTPS and trust
  only the controller's certificate, which it makes itself. Before, someone who could
  change traffic in the cluster could change the policy.
- On Kubernetes, a gateway always starts with its current configuration. Before, one
  that restarted because its `serviceAccountGrants` changed could, rarely, keep the old
  ones. The controller also has less access: it can no longer change ConfigMaps, except
  the one with its certificate.
- A gateway that stops gives calls 5 seconds to finish. It used to exit right away,
  which could leave an approval request on Kubernetes that nobody was waiting for.
- Sign-in works with identity providers whose issuer ends in a slash, such as Auth0.
  It doesn't matter whether `-oidc-issuer` has the slash.
- The audit log keeps its newest events when the machine loses power. Each is flushed
  to the disk before its call goes on, so a slow disk now slows down calls.

## 0.1.2

Security fixes for the audit log and the approvals pages, and fixes for
Kubernetes.

**Before you upgrade:**

- Let calls finish before you stop a gateway. One that 0.1.1 or older left
  unfinished is marked `unverified`, and `writ audit verify` fails for that log from
  then on.
- If another user on the machine reads `audit.db`, use the admin API instead
  (`writ audit tail -url`). Only the user the gateway runs as can read the file now.
- On Kubernetes, apply the new `writ-controller.yaml`, not only the new image. It
  lets the controller delete old `AccessRequest`s.

**What changed:**

- On Kubernetes, the approvals site lists every request, however many there are.
  It failed once they added up to 1 MB.
- The controller deletes old `AccessRequest`s: after 7 days
  (`-keep-access-requests`), or beyond the newest 200 of a gateway.
- When the controller restarts, gateways keep the policy they have until it has
  read the `WritPolicy`. With several replicas, each one serves it.
- The gateway no longer signs audit events that someone else added or changed while
  it was stopped. They're marked `unverified`, and `writ audit verify` fails and
  names them.
- A caller over its call limit gets one audit event a minute, with a count, not one
  for each refused call. New sessions are limited too, and idle ones close after an
  hour.
- More secrets are redacted: passwords in URLs, connection strings, and JSON inside
  text, and tokens that are recognizable by their shape.
- `audit.db` and `tokens.db` are created for the user the gateway runs as only.
  Existing files are changed when it starts.
- When an upstream program exits during a call, the call is recorded as
  `unavailable`, not `protocol_error`, and the next one reconnects.
- The approvals pages and the `writ` commands show invisible and control characters
  as escapes everywhere, not only in arguments.

## 0.1.1

Security fixes. Upgrade if you run 0.1.0.

**Before you upgrade:** each gateway's `-upstream-name` (on Kubernetes, the
`MCPUpstream`'s name) has to be listed under `upstreams` in the policy settings.
Calls to one that isn't are now denied, where they used to go ahead without its
protections. An empty entry is enough: `{"upstreams": {"tickets": {}}}`.

- Protected environments hold for every destructive Render tool, whatever other
  arguments the call has.
- A caller without access to a tool is refused before the gateway looks up what the
  call would act on, and isn't told about it.
- The gateway follows a server's redirects only within the same scheme, host, and
  port. If yours redirects elsewhere, set `-upstream-url` to the final address.
- On Kubernetes, gateways deny every call until there is a `WritPolicy`.

## 0.1.0

The first release. Writ stands between AI agents and an MCP server, and:

- **gives agents short-lived tokens** that say what they may do, for whom, and
  until when. The server's real credential stays in the gateway.
- **checks every call against policy**, written in Rego with settings in JSON,
  and shows agents only the tools they may use. A changed policy can be tried
  against past calls before it goes live.
- **waits for a person** on risky calls, with sign-in, a page to approve or deny
  on, and a message to a webhook such as Slack's.
- **records everything** in an audit log that shows when it was tampered with,
  and reports which access agents were given but never used.
- **notices when a server changes its tools**, and holds those tools until
  someone accepts them.
- **limits each agent**: how many calls a minute, and how many may wait for
  approval.

It works in front of any MCP server, over HTTP or stdio, and knows more about
Render's. A controller runs gateways on Kubernetes. The lab, `writ lab`, is a web
console to try policies and servers in sandboxes.

Start with [Running a gateway](https://github.com/brian-schoonmaker/writ/blob/v0.1.0/docs/operations.md),
and read the [threat model](https://github.com/brian-schoonmaker/writ/blob/v0.1.0/docs/threat-model.md)
for what Writ doesn't protect against.
