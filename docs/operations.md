# Running a gateway

How to run `writ serve` for real use: what it needs, every flag, and what to
watch and back up. To look around first, use the [lab](lab.md). For what Writ
protects against and what it doesn't, read the
[threat model](threat-model.md).

One gateway stands in front of one MCP server. Run one for each server your
agents use.

## Installing

Each [release](https://github.com/brian-schoonmaker/writ/releases) has:

- **An archive** for macOS and Linux, on Intel and ARM: the `writ` program, and
  the policies and scenarios to start from.
- **An image**, `ghcr.io/brian-schoonmaker/writ:<version>`, with `writ` and
  `writ-controller`.
- **Kubernetes manifests** that use the image. See [Kubernetes](#kubernetes).

For example, on a Mac with Apple silicon:

```sh
version=0.1.4
curl -fLO https://github.com/brian-schoonmaker/writ/releases/download/v$version/writ_${version}_darwin_arm64.tar.gz
tar -xzf writ_${version}_darwin_arm64.tar.gz
cd writ_${version}_darwin_arm64 && ./writ version
```

`SHA256SUMS` has the checksums. To check that GitHub Actions built a file or
image from this repository, use the [GitHub CLI](https://cli.github.com):

```sh
gh attestation verify writ_${version}_darwin_arm64.tar.gz --repo brian-schoonmaker/writ
gh attestation verify oci://ghcr.io/brian-schoonmaker/writ:$version --repo brian-schoonmaker/writ
```

A download made with a browser is quarantined on a Mac, which then refuses to
run it, because it isn't signed with an Apple certificate. Use `curl`, or clear
it with `xattr -d com.apple.quarantine writ`.

The image runs natively on Intel and ARM. If you run the Intel one on an ARM
machine anyway (`--platform linux/amd64`) and it crashes or hangs at random, the
emulator is too old: QEMU 6.2 and 7.0 corrupt its memory, and 8.1 and later
don't. Updating Docker Desktop updates QEMU.

Before upgrading, read the [changelog](../CHANGELOG.md): until 1.0, flags and
file formats may change. To build from source instead:

```sh
make lab-ui build             # ./bin/writ, with the lab's console (needs Node 22.22.2+)
docker build -t writ:dev .    # the image
```

The commands below are run from the unpacked archive or the repository, with
`writ` on your `PATH`.

## A minimal gateway

This puts Writ in front of an MCP server of your own, with policy, agent
tokens, and an audit log:

```sh
mkdir -p data
echo '{"upstreams": {"tickets": {"mode": "readwrite"}}}' > data/settings.json
writ policy build -settings data/settings.json -out data/policy.tar.gz

cat > data/opa.yaml <<EOF
bundles:
  writ:
    resource: file://$PWD/data/policy.tar.gz
EOF

export MCP_TOKEN=...          # the server's own credential, if it needs one
writ serve \
  -upstream-name tickets -upstream-url https://mcp.example.com/mcp -upstream-token-env MCP_TOKEN \
  -policy-config data/opa.yaml \
  -identity-dir data -audit-db data/audit.db \
  -listen 127.0.0.1:8790 -admin-listen 127.0.0.1:9790
```

Then give an agent a token and point it at the gateway:

```sh
export WRIT_ADMIN_URL=http://localhost:9790 WRIT_ADMIN_TOKEN_FILE=data/admin-token
writ token issue -agent triage-bot -for alice@example.com -scope tickets:read
```

The agent connects to `http://localhost:8790/mcp` and sends the token as
`Authorization: Bearer …`. The name in the scope and in the settings is the
gateway's `-upstream-name`. Calls to a server the settings don't list are denied.

**Before other machines can reach it**, put a reverse proxy with TLS in front
of `-listen` (and `-approvals-listen`). Writ serves plain HTTP, and tokens are
only as private as the connection. MCP sessions live in one process, so a proxy
in front of several gateways has to keep each client on the same one.

## Ports

| Flag | Who connects | Paths |
|---|---|---|
| `-listen` | Agents | `/mcp`, `/healthz`, and `/token` with `-k8s-token-exchange`. Without this flag Writ speaks MCP over stdio. |
| `-admin-listen` | Operators, on this machine | [The admin API](#the-admin-api). Keep it on loopback or a private network. |
| `-approvals-listen` | Approvers, in a browser | The approvals site and its dashboard. |

`/healthz` on the agents' port answers once the gateway has read the server's
tools. `-ready-timeout` is how long it waits for that at startup (1 minute).

## The upstream

| Flag | Meaning |
|---|---|
| `-upstream-url` | The MCP server's streamable HTTP endpoint. If it redirects to another host, use that URL: the gateway only follows redirects within the same one. |
| `-upstream-cmd` | Or a command to run, speaking MCP over stdio. It runs as the gateway's user, so run a server you don't trust in its own container instead. |
| `-upstream-env` | Variables to pass to that command, by name. It gets only `PATH`, `HOME`, and the like otherwise. |
| `-upstream-name` | The name used in scopes, policy, and the audit log. The policy settings have to list it. |
| `-upstream-preset render` | For [Render's MCP server](https://render.com/docs/mcp-server): its URL, its tools' classes, and looking up which environment a service is in. The key comes from `$RENDER_API_KEY`. |
| `-upstream-tool-class` | What a tool does, as `NAME=read`, `write`, or `destructive`; repeat for more. It overrides the server's own label. Tools nobody describes are denied. |

### When the server changes its tools

A server can change what a tool says about itself, including the label that makes
it read-only and the description that agents read. The gateway accepts the tools
it finds at its first start. After that it **holds** any tool that is new or
changed: agents don't see it, and calls to it are refused. The rest keep working.

```sh
writ tools list            # which are held
writ tools diff            # what changed
writ tools accept search   # shows it again, asks, and lets agents use it
```

`accept` takes several names, or `-all`; `-yes` skips the question. Held tools are
also in the gateway's log (`tool held`) and on the dashboard. Expect this after you
upgrade a server, and accept the tools once you've looked.

| Flag | Meaning |
|---|---|
| `-tools-file` | Where the accepted definitions are. The default is `tools.json` in `-identity-dir`. Without either, they last until the gateway stops. |
| `-tools-check-interval` | How often to look for changes (1 minute). It also looks when it connects, and before it forwards an approved call. |

To review tools in Git instead, commit what `writ tools export` prints and start
the gateway with `-tools-file`. It prints what the server offers now, including
held tools, so review the difference before you merge it. The file is read again at
each check.

All this compares what a server says about a tool. It can't tell whether the tool
does what it says.

### Its credential

Agents never see it, but the gateway holds it, so give it no more than the agents
need altogether. Then a mistake in the policy, or a compromised gateway, can't do
more than that.

For Render, [create an API key](https://render.com/docs/api-keys) for one workspace
and choose its permissions. The **Read only** button is more than it sounds: it
includes the values of environment variables and database passwords, so take those out
unless your agents need them. To let agents deploy, add **Run deployments**. Always
include reading services: Writ looks up which environment a service is in with the
same key.

Pick one source:

| Flag | Use it when |
|---|---|
| `-upstream-token-env` | The credential doesn't change while the gateway runs. |
| `-upstream-token-file` | Something else rotates it: a Kubernetes Secret volume, Vault Agent. The file is read again when it changes. |
| `-upstream-oauth-token-url` | A token service issues short-lived ones (OAuth client credentials). Also set `-upstream-oauth-client-id`, `-upstream-oauth-client-secret-env`, and `-upstream-oauth-scope` if it needs one. |

With the last two, the gateway picks up a new credential without a restart, and
if the server refuses the old one it fetches a new one and retries once. To
rotate a key by hand: create the new one, replace the file, wait for
`upstream credential rotated` in the log, then revoke the old one.

## Policy

`-policy-config` names an OPA configuration file, which says where the policy
bundle comes from. `${VAR}` in it is replaced from the environment. Without it
the gateway won't start, unless you pass `-no-policy`, which forwards every call
from anyone.

The rules are in `policies/writ/*.rego` and the settings in
`policies/writ/data.json`:

| Setting | Meaning |
|---|---|
| `allow_anonymous` | Whether calls without a Writ token are allowed. Keep it `false`. |
| `default_mode` | `readwrite` or `readonly`, for upstreams listed without a `mode`. |
| `upstreams.<name>` | An upstream agents may use. Calls to one that isn't here are denied, and its gateway says so when it starts. |
| `upstreams.<name>.mode` | Like `default_mode`, for one upstream. |
| `upstreams.<name>.protected_environments` | Environments where destructive calls are stopped. |
| `upstreams.<name>.protected_action` | What happens to those calls: `deny`, or `approve` to ask a person. |
| `upstreams.<name>.environments` | Names for environment IDs, such as Render's `evm-…`. |
| `upstreams.<name>.approval_classes` | Kinds of tool that always wait for a person, such as `["destructive"]`. Works for any server. |
| `upstreams.<name>.approval_timeout_seconds` | How long a call waits before it's denied. |
| `approvers.<name>` | Who may approve: emails or `@domain`. `*` covers every upstream. Nobody, if it's missing. |
| `lab_access` | Who may use a shared [lab](lab.md#running-it-for-a-team). |

Change the settings, or put only what differs in a file and pass it with
`-settings`. Test, then build:

```sh
writ policy test
writ policy build -settings production.json -out bundle.tar.gz
writ policy eval -settings production.json -upstream tickets -tool close_ticket -class destructive   # what would happen?
```

Before you publish, see what it would have done to the calls agents really made:

```console
$ writ policy replay -settings production.json -since 30d
412 calls from 2026-11-26 09:00 to 2026-12-26 09:00, decided by the policy in policies (revision 704875ab8717)

410 the same, 2 different:

THEN     NOW     CALLS  WHO                   TOOL            LAST              WHY
allowed  denied  2      deploy-bot for alice  trigger_deploy  2026-12-26 08:41  upstream "render" is read-only; …
```

It reads the audit log and token records through the [admin API](#the-admin-api) and
changes nothing. "Then" is what happened at the time, so if the policy has changed
since, replay the published one first to see which differences aren't new. It can't
tell you about calls nobody made; write tests for those.

Publish the bundle to any HTTPS server that supports ETags, such as S3 or GCS;
running gateways pick up a new one by themselves.
[`production.example.yaml`](../deploy/opa/production.example.yaml) shows that
setup, with decision logs. If a gateway can't evaluate the policy, it denies the
call.

## Agent tokens

`-identity-dir` turns tokens on and holds the signing key and the list of issued
tokens. Without it, tokens are refused.

```sh
writ token issue -agent deploy-bot -for alice@example.com -task "ship v2" -scope render:write -ttl 30m
writ token list
writ token revoke <id>
writ report                 # what each agent may do and what it did, with narrower scopes to use
```

Tokens last 15 minutes unless `-ttl` says otherwise, 24 hours at most. A token works on
the gateway that issued it. Its scopes say the most it can do; every rule in the policy
still applies.

| Scope | Allows |
|---|---|
| `render:read` | Every read tool. `:write` adds those that write, and `:destructive` all the rest. |
| `render/list_logs` | That tool only, whatever its class. |
| `render:read@staging`, `render/list_logs@staging` | The same, but only on targets in that environment. |

Give a token several to add them up. This one is for finding out why staging is slow:

```sh
writ token issue -agent debug-bot -for alice@example.com \
  -scope render/list_services,render/list_logs@staging,render/get_metrics@staging
```

Environments go by the name in the policy's `environments`, or by their ID if it isn't
there. They need Writ to know what a call touches, which it does for Render's services,
databases, and Key Value stores. A call that names nothing Writ can look up, such as
`list_services`, is denied under an `@` scope, so allow those tools without one. Their
results do cover every environment. For other servers, use scopes for tools; every call
under an `@` scope is denied.

On Kubernetes, a workload can ask for less than its `serviceAccountGrants` allow, but not
for one tool when they allow only `:read` or `:write`: the exchange doesn't know what
class a tool has. Name the tool in the grant instead.

An agent is shown only the tools it could use. If one is missing, check the token's
scopes, the upstream's `mode`, and that the tool has a class (`writ tools list`).
An agent that sees no tools at all probably has no valid token; the gateway's log
says why (`shown none`). The rule is in `policies/writ/tools.rego`, and the tools it
hides are refused if called anyway.

### Limits

So that an agent stuck in a loop can't flood the server or the people who approve,
each one has limits. They're counted for the agent and the person it acts for,
however many tokens it has. Callers without a token share one count.

| Flag | Meaning |
|---|---|
| `-agent-calls-per-minute` | Calls an agent may make a minute (300). They may come all at once. |
| `-agent-waiting-approvals` | Calls it may have waiting for approval (10). One it gave up on still counts until it would have expired. |

0 is no limit. A call over the limit is refused. The audit log and the gateway's log
say so once a minute for each agent, with how many more were refused since the last
time. An agent may also start as many sessions a minute as calls, or 300 if that's
more. A session closes after an hour without requests. A restart starts the counts again.

## Approvals

When policy says a person must decide, the call waits. There are two ways to
decide:

- **The approvals site**, for a team. Approvers sign in with your identity
  provider (OpenID Connect).
- **`writ approve <id> -as EMAIL`** or `writ deny`, for a gateway without the
  site. The admin token is what's trusted; the name is only claimed.

With neither `-admin-listen` nor a site, those calls are denied.

```sh
export WRIT_OIDC_CLIENT_SECRET=... WRIT_APPROVALS_WEBHOOK=https://hooks.slack.com/...
writ serve ... \
  -approvals-listen 127.0.0.1:8795 -approvals-url https://approvals.example.com \
  -oidc-issuer https://accounts.google.com -oidc-client-id <id> \
  -approvals-webhook-env WRIT_APPROVALS_WEBHOOK
```

Register `<approvals-url>/callback` as the redirect URI with your provider, and
list the approvers in the policy.

The person an agent acts for can't approve its calls (the two-person rule). So a call
that needs approval has to come with a token that names them: `-for` when you issue
it, or `onBehalfOf` in the `serviceAccountGrants` on Kubernetes. If the token names
nobody, or there is no token, the call is denied at once.

| Flag | Meaning |
|---|---|
| `-approvals-url` | The site's public address, used in links. |
| `-oidc-issuer`, `-oidc-client-id`, `-oidc-client-secret-env` | Your identity provider and this site's registration with it. The secret comes from `$WRIT_OIDC_CLIENT_SECRET` by default. |
| `-oidc-backchannel` | The provider's address for the gateway, when browsers use another one. |
| `-approvals-webhook-env` | The variable holding a Slack-compatible webhook URL, told about each request and decision. |
| `-approvals-site-link` | Links to your other sites, as `name=URL`. |
| `-approval-timeout` | How long a call waits when policy doesn't say (2 minutes). |
| `-approval-max-timeout` | The longest any call may wait (1 hour). |

An agent's MCP client has its own timeout; make it longer than the approval's.
Waiting requests are in memory, so a restart cancels them.

## The audit log

`-audit-db` records every call in a SQLite file. A call that can't be recorded
isn't forwarded, so a full disk stops the gateway's work. Writ never deletes
events: watch the file's size. Each event is flushed to the disk before its call
goes on, twice a call, so a slow network disk slows down every call. On a Mac, a
power cut can still lose the newest events, because the system doesn't wait for the
disk itself.

```sh
writ audit tail -url $WRIT_ADMIN_URL -f
writ audit verify -url $WRIT_ADMIN_URL       # is the chain intact?
```

Each finished call is chained to the one before it and signed. To make that
worth something against a person who can edit the file:

- Keep the signing key on another volume, with `-audit-key`.
- Send the gateway's log somewhere else. It includes the chain's latest position
  (`audit head`), every minute by default (`-audit-head-interval`). Given one,
  `writ audit verify -url … -head <seq>:<hash>` also notices missing recent events.

To check a copy without trusting the gateway, save the public key ahead of time:

```sh
writ audit verify -db copy.db -public-key audit.pub
```

## Traces

`-otel-endpoint` (or `$OTEL_EXPORTER_OTLP_ENDPOINT`) sends one trace for each
call to an OpenTelemetry collector over OTLP/HTTP. `-otel-service` names the
service (`writ-<upstream>` by default). Traces have no arguments or results, and
each audit event has its trace ID.

`-v` also logs every forwarded call.

## The admin API

The `writ` commands use it, and so can you. Every request needs the admin token,
which the gateway writes to `admin-token` in `-identity-dir` at first start.
`-admin-token-file` puts it elsewhere, and `$WRIT_ADMIN_TOKEN` sets it. Whoever
has it can issue any token on this gateway.

```sh
curl -s -H "Authorization: Bearer $(cat data/admin-token)" "http://localhost:9790/audit/events?limit=3"
```

| Path | What |
|---|---|
| `GET`, `POST /tokens`, `POST /tokens/{id}/revoke` | Agent tokens |
| `GET /tools`, `POST /tools/{name}/accept` | The server's tools, and accepting held ones |
| `GET /approvals`, `POST /approvals/{id}/approve`, `…/deny` | Waiting calls. With an approvals site, decisions are only made there. |
| `GET /audit/events`, `/audit/head`, `/audit/verify`, `/audit/public-key` | The audit log |
| `GET /report/privileges` | The least-privilege report |
| `GET /credentials` | The upstream credential's source, fingerprint, and expiry, never the credential |
| `GET /healthz`, `/.well-known/jwks.json` | Open to anyone who can connect |

The commands take the address from `-url` or `$WRIT_ADMIN_URL` (`writ audit`
only from `-url`), and the token from `$WRIT_ADMIN_TOKEN`, `-admin-token-file`, or `$WRIT_ADMIN_TOKEN_FILE`.

## What to back up

| File | If you lose it |
|---|---|
| `audit.db` | The record of what agents did. Copy it with `sqlite3 audit.db ".backup copy.db"`, since recent events may be in `audit.db-wal`. |
| `audit-signing.key` | A new key is made, and older signatures no longer match it. |
| `signing.key`, `tokens.db` | Agents need new tokens. |
| `tools.json` | The next start accepts whatever tools the server offers then. |
| `admin-token` | A new one is made at the next start. |

Two gateways can't share these files.

## Kubernetes

The controller runs a gateway for each `MCPUpstream` and gives them all the
policy in the `WritPolicy` named `default`. List each `MCPUpstream` under its
`upstreams`: calls to one that isn't there are denied, and `kubectl get mcpupstreams`
shows it as not ready, with the reason `NotInPolicy`. To try it on a local cluster,
with a simulated Render:

```sh
make kind-up         # a kind cluster with the controller and the demo
make kind-forward    # gateway :8794, admin :9794, approvals :8795, sign-in :8796, inbox :8797
make kind-down
```

For your own cluster, use the manifests from a release:

```sh
release=https://github.com/brian-schoonmaker/writ/releases/download/v0.1.4
kubectl apply -f $release/writ-controller.yaml
kubectl apply -f $release/writ-approvals.yaml     # after the ConfigMap and Secret below
```

To use an image from your own registry, replace
`ghcr.io/brian-schoonmaker/writ` in both files. The controller's has it twice:
its own image, and `-gateway-image` for the gateways it starts.

- **An upstream**: see
  [`mcpupstream-render.yaml`](../deploy/k8s/demo/mcpupstream-render.yaml). Its
  credential is a Secret, mounted as a file, so updating the Secret rotates it.
  Whoever creates one, or changes its Secret, URL, or preset, needs `get` or
  `use` on the Secret.
- **Policy**: see [`writpolicy.yaml`](../deploy/k8s/demo/writpolicy.yaml). It has
  the settings above in camelCase. The demo allows anonymous calls; yours
  shouldn't.
- **Agents in the cluster need no secret.** A pod trades its projected
  ServiceAccount token (audience `writ:<upstream>`) for a Writ token at the
  gateway's `/token` (RFC 8693, `-k8s-token-exchange`). `serviceAccountGrants` on
  the `MCPUpstream` says who gets which scopes, and whom each one acts for
  (`onBehalfOf`), which calls that need approval require.
- **Approvals** are `AccessRequest` objects (`-k8s-approvals`), decided on one
  site for the cluster, `writ approvals-site`. Its address, identity provider,
  and webhook are in a ConfigMap and a Secret:
  [`approvals-config.yaml`](../deploy/k8s/demo/approvals-config.yaml). The API
  server lets nothing else approve a request. The controller deletes requests
  that ended after 7 days (`-keep-access-requests`), or sooner beyond the newest
  200 of a gateway. The audit log keeps who approved what.

**To let a team connect a Secret** without letting it read Secrets with `kubectl`,
give it the verb `use`:

```yaml
kind: Role
rules:
  - apiGroups: [""]
    resources: [secrets]
    resourceNames: [render-api-key]
    verbs: [use]
```

The team chooses the URL the Secret is sent to, so only do this for people you'd
trust with it. With a GitOps tool, the tool needs the access, and who may merge to its
repository decides ([ADR 0035](adr/0035-connecting-a-secret.md)).

**The controller has a key of its own,** in the Secret `writ-controller-tls`. Gateways
fetch the policy over HTTPS and trust only the certificate that goes with it, so nobody
on the network can change it. The controller makes both when it first starts. If the
key may have leaked, replace it:

```sh
kubectl -n writ-system patch secret writ-controller-tls --type merge -p '{"data":null}'
kubectl -n writ-system rollout restart deploy/writ-controller
kubectl -n writ-system rollout status deploy/writ-controller
kubectl -n writ-system rollout restart deploy/writ-approvals
```

The gateways restart by themselves ([ADR 0036](adr/0036-policy-over-https.md)).

**To keep a gateway's records, give it storage:**

```yaml
spec:
  storage: {size: 10Gi}     # and storageClassName, if not the default
```

Its audit log, keys, issued tokens, and accepted tools are then on a
PersistentVolumeClaim called `writ-gw-<name>`. The claim stays when you delete the `MCPUpstream`, and one made
again with the same name carries on from it, so delete the claim yourself once
you no longer need the records. Such a gateway has one replica, and agents can't
reach it for a few seconds while it's replaced.

To decide in Git which tools agents may use, name a ConfigMap that has them:

```sh
writ tools export > tools.json      # from a gateway you've checked
kubectl -n my-namespace create configmap my-tools --from-file=tools.json
```

```yaml
spec:
  toolsConfigMap: my-tools
```

Tools that don't match it are [held](#when-the-server-changes-its-tools). Accept
them by editing the ConfigMap, which takes a minute or two to reach the gateway.
With neither this nor `storage`, a new pod accepts the tools it finds.

To change the [limits](#limits) from their defaults:

```yaml
spec:
  agentLimits: {callsPerMinute: 600, waitingApprovals: 5}
```

Each replica counts for itself, so with two an agent can get up to twice as much.

Without `storage`, the audit log, keys, and tokens are lost when the pod is
replaced, and with more than one replica each has its own. Either way the signing
key is next to the log, so send the gateway's logs somewhere else to be able to
notice missing events.
