# Threat model

Writ sits between AI agents and the MCP servers that can change real
infrastructure. This document lists what it protects, who it protects it
from, how each part defends itself, and what it doesn't defend against yet.
It covers the open-source gateway. Each mitigation links to
the decision record that explains it.

## What we protect

| Asset | Why it matters |
|---|---|
| The upstream credential (e.g. a Render API key) | It can do everything it was given permission for, whatever the policy says, so agents never see it. |
| Upstream state (services, deploys, data) | Changing it is the reason agents are dangerous. |
| The policy | It decides what agents may do. Changing it changes everything. |
| Approval decisions | A forged approval is a production deploy nobody agreed to. |
| The audit log | After an incident it's the only account of what happened and who allowed it. |
| Signing keys (agent tokens, audit chain) | Whoever has them can mint identities or rewrite history. |

## Who we defend against

1. **A misbehaving agent.** It's prompt-injected, buggy, or overeager, and it
   holds a valid Writ token. This is the main case.
2. **A stolen agent token**, used from somewhere else.
3. **A network attacker** who can reach the gateway's MCP port.
4. **An insider without admin rights**: someone who can open the approvals
   site or reach the cluster API, but isn't an approver or cluster admin.
5. **Someone with access to stored data**: the audit file, a backup, or the
   volume it lives on, but not the running gateway.

**Out of scope:** a compromised gateway process or host, a malicious
upstream MCP server (Writ sends the upstream's results back unchanged), and
a malicious cluster admin. See [Residual risks](#residual-risks).

## Trust boundaries

```
 agent ──(1) MCP + Writ token──▶ ┌──────────── gateway ────────────┐ ──(4) upstream credential──▶ upstream MCP
                                 │ identity → policy → approval →  │
 approver ─(2) SSO, browser────▶ │ audit (hash chain) → forward    │ ──(5) OTLP traces──▶ collector
                                 └─────┬──────────────────┬────────┘
 operator ─(3) admin API (admin token, loopback only)      │ policy bundle (OPA / controller)
```

## By component (STRIDE)

### Agent tokens

| Threat | Mitigation |
|---|---|
| Spoofing: a forged or foreign token | Ed25519 JWTs, algorithm pinned to EdDSA, audience is this gateway, expiry checked: 401 otherwise ([ADR 0010](adr/0010-agent-identity.md)). |
| Spoofing: hijacking another caller's session | Sessions are bound to the identity that opened them (403). |
| A stolen token | Lifetime of 15 minutes by default (24 hours at most), scopes narrow it to a class of tool or to single tools, and for Render to one environment ([ADR 0038](adr/0038-tool-and-environment-scopes.md)), `writ token revoke` ends it, and revocations survive restarts. |
| Elevation: a workload asking for more than it was granted | RFC 8693 exchange accepts only a projected ServiceAccount token with the right audience, and scopes can only narrow what the grant allows ([ADR 0013](adr/0013-workload-identity.md)). |
| Anonymous calls | Allowed only if policy says so (`allow_anonymous`), and missing or malformed settings deny. Off by default; the simulator-only setups turn them on with `deploy/opa/simulators.json` ([ADR 0023](adr/0023-safe-defaults.md)). |
| A gateway started without policy | `writ serve` refuses, unless `-no-policy` says it's intended. |

### Policy

| Threat | Mitigation |
|---|---|
| Tampering: a modified policy bundle | Bundles come from the operator's bundle server, a file, or the controller's CRD ([ADR 0007](adr/0007-opa-policy.md), [ADR 0012](adr/0012-kubernetes-controller.md)). Each decision records the bundle revision in the audit log. |
| Unclassified or new upstream tools | Denied until classified. An unknown target resource (e.g. a service the resolver can't find) is denied too ([ADR 0008](adr/0008-resource-resolution.md)). |
| A server that changes a tool after it was accepted: a new label, or a description with instructions for agents | The tool is hidden and refused until an operator accepts the change ([ADR 0028](adr/0028-pinned-tools.md)). The review shows invisible characters, and accepts only the definition it showed. |
| An agent that floods the server, or asks for so many approvals that people stop reading them | Limits for each agent and the person it acts for. Hanging up on a request doesn't free its place ([ADR 0029](adr/0029-agent-limits.md)). |
| A tool definition that crashes the gateway | Definitions MCP doesn't allow cost the server that tool only. |
| Arguments the upstream reads differently than policy did | Duplicate keys and other ambiguous JSON are refused, and the upstream gets the arguments re-encoded from what policy judged ([ADR 0022](adr/0022-admin-token.md)). |
| Destructive Render tools that act on something other than a service (Blueprints, workflows) | Denied: which environment they touch is unknown. A service named in such a call doesn't count ([ADR 0033](adr/0033-ask-before-looking.md)). |
| A gateway whose name isn't in the policy settings, such as a typo | Every call is denied, and the gateway says why when it starts ([ADR 0033](adr/0033-ask-before-looking.md)). On Kubernetes, the `MCPUpstream` isn't `Ready`. |
| An agent that names many targets in one call, to make the gateway send many requests | At most 20 are looked up. The rest count as unknown ([ADR 0038](adr/0038-tool-and-environment-scopes.md)). |
| Learning about a target through denials | A caller that could never use the tool is refused before the gateway looks the target up. |
| Malformed settings, or a fact missing from a lookup | Denied, not skipped: denials don't depend on values that only their message needs ([ADR 0023](adr/0023-safe-defaults.md)). |
| Policy engine errors | Fail closed: a call is denied if the policy can't be evaluated. |
| Information disclosure in decision logs | OPA's decision log masks arguments (`system/log/mask.rego`). |

### Approvals

| Threat | Mitigation |
|---|---|
| Spoofing an approver | OIDC sign-in (code flow with PKCE), signed session cookies, and approvers named in policy ([ADR 0014](adr/0014-approver-experience.md)). |
| Approving your own request | The two-person rule: the person an agent acts for can't approve its call. A call that needs approval and doesn't say whom the agent acts for is denied ([ADR 0037](adr/0037-approval-needs-a-person.md)). Whoever issues the token, or writes the `MCPUpstream`, is trusted to name the right person. |
| CSRF or clickjacking on the approvals site | CSRF tokens, Origin check, `SameSite` cookies, a strict CSP, `frame-ancestors 'none'`. |
| Forging a decision on Kubernetes | A ValidatingAdmissionPolicy lets only the approvals site's ServiceAccount set Approved or Denied. Even cluster admins using `kubectl` can't ([ADR 0015](adr/0015-kubernetes-approvals.md)). |
| An approval outliving what it was based on | Before forwarding, the gateway checks the token, the target, and the policy again. A revoked token, a policy that now denies, or new reasons to ask stop the call ([ADR 0022](adr/0022-admin-token.md)). |
| An approver who isn't shown everything | The request lists every value that was redacted and shows invisible characters as escapes. Arguments too long to show in full can't be approved. |
| Someone who isn't an approver reading what agents are doing | The site lists and opens requests only for approvers of their upstream. A policy that doesn't say, or fails, shows them to nobody ([ADR 0024](adr/0024-secrets-stay-put.md)). |
| A request waiting forever | Every approval times out (the policy's timeout, capped by the gateway), and a timeout denies. |
| Notification links leaking | A link only opens the request. Acting on it needs an approver's SSO sign-in. Webhook URLs are kept out of logs and errors. |

### Audit log

| Threat | Mitigation |
|---|---|
| Repudiation: "the agent never did that" | Every call is recorded before it's forwarded. If the record can't be written, the call isn't forwarded ([ADR 0006](adr/0006-audit-log.md)). Events name the agent, the person it acted for, the token, the policy decision and revision, and the approver. |
| Tampering: editing or deleting events | A hash chain plus Ed25519 signatures. `writ audit verify` names the event that changed or the place where events are missing ([ADR 0019](adr/0019-hardening.md)). |
| Tampering: rewriting the whole chain | Needs the audit signing key, which belongs on a different volume from the log (`-audit-key`). |
| Tampering: adding events, or changing unfinished ones, while the gateway is stopped, for it to sign when it starts | An event is signed as soon as the call starts. One without that signature is marked `unverified`, and `writ audit verify` fails ([ADR 0034](adr/0034-only-its-own-records.md)). |
| An agent that fills the disk with refused calls | One event a minute with a count. Names that callers choose are cut at 200 characters ([ADR 0034](adr/0034-only-its-own-records.md)). |
| Text that acts on the reader's terminal, or looks like something else | The `writ` commands and the approvals pages show control and invisible characters as escapes. |
| Another user on the machine reading it | The gateway creates its database files for its own user only. |
| Losing the newest events in a power cut, which would look like deleted ones | Each event is flushed to the disk before its call is forwarded, and before the head is logged. |
| Tampering: deleting the newest events | The gateway logs its head (seq and hash) every minute. Kept elsewhere, it lets `writ audit verify -head` catch truncation. |
| Information disclosure | Arguments are redacted before they're stored (secret-looking names, environment variable values, passwords in URLs and connection strings, tokens with a known shape), long values are truncated, and results are never stored. Neither is what an upstream said in an error ([ADR 0024](adr/0024-secrets-stay-put.md)). |

### Upstream credential

| Threat | Mitigation |
|---|---|
| Disclosure to agents | Agents never receive it. The gateway adds it to upstream requests. Status endpoints and the dashboard show only a fingerprint. |
| Disclosure to an upstream started with `-upstream-cmd` | It gets `PATH`, `HOME`, and the like, plus what `-upstream-env` names, not the gateway's other secrets ([ADR 0024](adr/0024-secrets-stay-put.md)). |
| Disclosure in the upstream's URL (`?key=…`) | Connection errors in the audit log, and those shown to agents, don't include the URL. The gateway's own log does. |
| Disclosure to another server by a redirect | Redirects are followed only within the same scheme, host, and port. |
| A leaked key staying valid | Short-lived credentials from a token service, or a file that something else rotates. Rotation needs no restart, and a revoked key is replaced and the request retried ([ADR 0017](adr/0017-short-lived-upstream-credentials.md)). |
| Disclosure in traces or logs | Spans carry tool names, decisions, and outcomes, never arguments or headers. |

### Admin API

| Threat | Mitigation |
|---|---|
| Another process or user on the machine issuing tokens, approving, or reading the audit log | Every request needs the admin token, from a file only the gateway's user can read ([ADR 0022](adr/0022-admin-token.md)). It also listens on loopback only (Docker publishes it on the host's loopback; on Kubernetes it's the pod's loopback, reachable with RBAC on `pods/portforward`). |
| A web page driving it through the operator's browser, including by DNS rebinding | Pages don't have the token, and requests with browser headers (`Origin`, `Sec-Fetch-Site`) are refused. |
| Approving under someone else's name | With an approvals site, decisions are only made there, signed in. Without one, the approver name is claimed, but the approver list and the two-person rule still apply, and the record says `via: admin`. `issuedBy` on a token is claimed too. |

### Kubernetes

| Threat | Mitigation |
|---|---|
| A compromised gateway pod | Non-root, read-only root filesystem, all capabilities dropped, RuntimeDefault seccomp, its own ServiceAccount ([ADR 0012](adr/0012-kubernetes-controller.md)). |
| Changing the policy on its way to a gateway, or posing as the controller | Gateways and the approvals site fetch it over HTTPS and trust the controller's own certificate only ([ADR 0036](adr/0036-policy-over-https.md)). |
| The controller reading Secrets | It can read one, by name: its own key. |
| The controller granting too much | It can only bind the `writ-gateway` ClusterRole (`bind` limited by `resourceNames`), so it can't escalate. |
| An agent that fills the cluster with approval requests | The controller keeps the newest 200 ended ones of each gateway. How many may wait at once is limited ([ADR 0029](adr/0029-agent-limits.md)). |
| Bad custom resources | CEL validations, an immutable AccessRequest spec, and decisions that are final once made. |
| Getting a Secret by naming it in an `MCPUpstream` with a URL of your own | The API server refuses it unless the author has `get` or `use` on that Secret ([ADR 0035](adr/0035-connecting-a-secret.md)). With GitOps the author is the tool, so who may merge counts. |
| The upstream Secret | Mounted read-only as a file (mode 0440) and never put in environment variables. |

### Traces (OpenTelemetry)

| Threat | Mitigation |
|---|---|
| Disclosure to the trace backend | Spans don't include arguments, results, tokens, or credentials. The trace ID links a span to its audit event, and the details stay in the audit log. |
| Trace context from agents | An incoming `traceparent` only joins the agent's trace. It grants nothing and isn't trusted for decisions. |
| Telemetry outages | Export is asynchronous and batched, so a down collector never blocks or fails a call. |

### Scenario lab

| Threat | Mitigation |
|---|---|
| Someone on the network using the lab (it can start gateways, issue sandbox tokens, write files) | Loopback only unless sign-in is on (`-oidc-issuer`); then every request needs a session, and the lab policy (`data.writ.lab.decision`) allows view, edit, run, and decide separately ([ADR 0021](adr/0021-lab-sign-in.md)). |
| Approving as someone else | Signed in, decisions are made as the session's person; naming anyone else is refused (403). |
| A hostile web page driving the lab through a visitor's browser | The Host must be loopback or the lab's own (no DNS rebinding); writes must be JSON from the same origin (no cross-site forms, no CORS); cookies are `HttpOnly` and `SameSite=Lax`; the console has a strict CSP with no inline scripts and no framing. |
| Open redirects through sign-in | `next` accepts local paths only. |
| Sandboxes changing real systems | Simulators by default. A real MCP server is read-only until its setup sets the mode, and pointing the console at another server resets that ([ADR 0025](adr/0025-real-servers-in-the-lab.md)). Sandboxes listen on loopback. |
| Running programs, or taking credentials, by editing a setup | Commands and credentials are only in the operator's `-servers` file; setups name them. A token typed in the console is tied to one exact URL, kept in memory, and never returned. Redirects aren't followed, and tokens need https beyond this machine. |
| Making a shared lab connect to internal addresses | With sign-in, servers by URL are off unless started with `-allow-urls`. |

## Residual risks

What Writ doesn't defend against today, roughly in order of importance:

1. **A compromised gateway** has the upstream credential, the token signing
   key, and the audit signing key. Short-lived upstream credentials limit
   how long a stolen key is useful, and ones with few permissions limit what
   it can do ([how to choose them](operations.md#its-credential)). Remote signing
   (KMS or HSM) and off-host audit shipping would reduce the rest.
2. **Results from a malicious upstream** go back to the agent unchanged,
   including any prompt injection in them. Writ controls what agents do
   through it, not what they read.
3. **Audit truncation** is detected only against a head kept somewhere else.
   Out of the box that copy is the gateway's own log output. Production
   should ship logs off the host, or add an external anchor (a transparency
   log or a write-once bucket).
4. **On Kubernetes, audit logs last only if you ask.** Without `storage` on the
   `MCPUpstream`, they're lost when the pod is replaced. With it, the signing
   key is on the same volume as the log, so whoever can change that volume can
   re-sign it, and only a head kept elsewhere shows it.
5. **The admin token** is one shared secret with full rights over its
   gateway. A process running as the gateway's user can read it, and it
   doesn't say which operator acted.
6. **A malicious cluster admin** can change the ValidatingAdmissionPolicy
   or the controller. Kubernetes trusts cluster admins, and so does Writ.
   Someone who can edit Deployments in a gateway's namespace can point it at
   another policy, until the controller puts it back.
7. **Denial of service**: each agent's calls and waiting approvals are limited,
   but in memory for each replica. Nothing limits requests with bad tokens, or
   those that aren't calls, and callers without a token share one limit, so one
   of them can use it up for the rest. Put a proxy with its own limits in front
   of a gateway that others can reach.
8. **Dependency vulnerabilities**: dependencies are pinned and CI runs
   golangci-lint (including gosec), govulncheck, and `npm audit`, the last two
   every day as well. They only know published vulnerabilities, and an update
   waits a week in case the new release is the problem.
9. **An upstream started with `-upstream-cmd`** runs as the gateway's user.
   It can read the gateway's files, including its keys, and on Linux the
   environment the gateway started with. Run a server you don't trust in its
   own container and connect with `-upstream-url`.
10. **The gateway's own log** has connection and protocol errors in full,
    which can quote the upstream or its URL. Restrict who reads it.
11. **A real server's own tool annotations** decide what counts as read-only,
    in the lab and in `writ serve`, except for tools the operator has given a
    class (`-upstream-tool-class`, `toolClasses`). A server that lies about a
    tool from the start is believed, and so is one that changes what a tool does
    without changing what it says; use a read-only credential for one you don't
    trust. On Kubernetes, without `storage` or `toolsConfigMap`, every new pod is
    a new start. In a shared lab, results from real servers show to
    everyone who may view runs.
12. **The lab doesn't audit its own users.** Runs live in memory, and who
    edited which file is left to version control. Saving a scenario writes
    the workspace directly.
