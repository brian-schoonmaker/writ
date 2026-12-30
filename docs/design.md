# Design: access and governance for AI agents

Teams are giving AI agents the same access people have: long-lived keys that can
do anything, with no record of who asked for what. Writ is a working answer to
that. This document explains the problem, how the design answers it, what it
costs, and how it would grow from one team to a platform with many customers.

**Parts 1 to 5 are built and tested in this repository. Part 6 is a proposal and
isn't.**

1. [The problem](#1-the-problem)
2. [The design](#2-the-design)
3. [The experience](#3-the-experience)
4. [Decisions and what they cost](#4-decisions-and-what-they-cost)
5. [Reliability, speed, and operations](#5-reliability-speed-and-operations)
6. [From one team to a platform](#6-from-one-team-to-a-platform) (proposal)
7. [Open questions](#7-open-questions)

## 1. The problem

An agent that can deploy a service can deploy the wrong one. It may be mistaken,
or it may have read an instruction hidden in a web page. Today's usual controls
don't fit:

| Usual control | Why it falls short for agents |
|---|---|
| An API key in the agent's configuration | It never expires, does everything, and names no one. If it leaks, all of it leaks. |
| Asking the agent to be careful | A prompt is not a permission. |
| Turning the agent off for anything risky | Teams lose the value, or work around the rule. |
| Reading the logs afterwards | They show the key that was used, not the agent, the person, or why it was allowed. |

**Goals**

- An agent gets only what its task needs, for minutes, on behalf of a named
  person.
- The ordinary path stays fast. A person is asked only when it matters.
- Every decision can be explained, to the agent, the approver, and an auditor.
- When something breaks, nothing gets through by accident.

**Not goals:** judging whether an agent's reasoning is sound, or filtering what
servers send back to it. Writ governs what agents do, not what they read.

## 2. The design

One gateway stands between agents and each MCP server. Agents and servers need no
changes: both sides speak ordinary MCP.

```mermaid
flowchart LR
    subgraph Callers
        A["AI agent"]
        W["Workload<br/>in a cluster"]
    end
    subgraph Writ["Writ gateway"]
        direction LR
        I["Identity"] --> P["Policy"] --> H["Approval<br/>if needed"] --> F["Forward"]
        L[("Audit log")]
        I -.-> L
        P -.-> L
        H -.-> L
        F -.-> L
    end
    S["MCP server"]
    B["Policy bundle<br/>reviewed in Git"]
    U["Approver"]
    D["Identity<br/>provider"]

    A -- "short-lived token" --> I
    W -- "exchanged token" --> I
    F -- "server's credential" --> S
    B --> P
    U -- "decides" --> H
    U -- "signs in" --> D
```

### One call, start to finish

This is a call that needs a person. Most calls skip the middle part.

```mermaid
sequenceDiagram
    autonumber
    actor Bob as Approver
    participant Agent
    participant Gateway
    participant Policy as Policy engine
    participant Server as MCP server

    Agent->>Gateway: deploy to production (token)
    Gateway->>Gateway: Check the token, record the call
    Gateway->>Server: What does this touch?
    Server-->>Gateway: Service in production
    Gateway->>Policy: Agent, tool, target
    Policy-->>Gateway: A person must approve
    Gateway-->>Bob: Message with a link
    Bob->>Gateway: Signs in, approves
    Gateway->>Policy: Is Bob allowed to approve this?
    Policy-->>Gateway: Yes
    Gateway->>Gateway: Check token, target, and policy again
    Gateway->>Server: The call, with the server's credential
    Server-->>Gateway: Result
    Gateway->>Gateway: Seal the audit event
    Gateway-->>Agent: Result
```

Step 11 matters. A call can wait an hour, and by then the token may be revoked,
the policy stricter, or the target moved. An approval covers what the approver
saw and nothing else.

### Who holds which credential

No single party holds a credential that is both long-lived and powerful, except
the gateway, and even its own can be short-lived.

```mermaid
flowchart TB
    subgraph People
        IDP["Company identity provider"] -- "OpenID Connect + PKCE" --> Sess["Browser session"]
    end
    subgraph Agents
        Op["Operator"] -- "issues, scoped" --> Tok["Writ token<br/>15 minutes"]
        SA["Workload identity token<br/>from the platform"] -- "OAuth token exchange<br/>RFC 8693" --> Tok
    end
    subgraph GatewayOnly["Gateway only"]
        STS["Token service or<br/>rotated secret"] -- "refreshed, no restart" --> Up["MCP server credential"]
    end
    Sess -- "may approve,<br/>if policy says so" --> G(("Call"))
    Tok -- "says who, for whom,<br/>and how far" --> G
    Up -- "added last,<br/>never shown" --> G
```

A token carries the agent, the person it acts for, the task, and scopes. A scope can be
for a class of tool (`tickets:read`), for one tool (`tickets/search`), or for either in
one environment (`tickets:read@staging`). Scopes set the most a token can do. Policy can
only take away from that.

### How a decision is made

Authorization combines three things: what the token grants (scopes), what the
call touches (attributes of the target), and who may decide (named approvers).
The rules are [OPA](https://www.openpolicyagent.org/) policies with their own
tests. A denial always wins.

```mermaid
flowchart TD
    C(["Call"]) --> K["Is it known what the tool does?"]
    K -- yes --> S["Does the token's scope cover it?"]
    S -- yes --> R["If it changes something, is the target known?"]
    R -- yes --> E["Is the environment or kind of tool protected?"]
    E -- "yes, set to ask" --> Q["Approved in time, by someone allowed to?"]
    Q -- yes --> N["Still true when checked again?"]
    N -- yes --> OK(["Allow"])
    E -- no --> OK
    K -- no --> X(["Deny, and say why"])
    S -- no --> X
    R -- no --> X
    E -- "yes, set to deny" --> X
    Q -- no --> X
    N -- no --> X
```

## 3. The experience

Security that is hard to use gets switched off. Each person involved has one
place to go, and sees only what they need.

| Who | What they want | What they get |
|---|---|---|
| **Agent developer** | Not to be blocked for no reason | A URL and a token. A refusal says which rule, so the agent, or its author, can act on it. |
| **Approver** | To decide quickly, from a phone | A message with a link, then one page: who is asking, for whom, what it touches, and why it was stopped. Anything redacted is listed. |
| **Policy owner** | To change a rule without breaking a team | [The lab](lab.md): run the same scenario against the old and new policy and see which steps change, before anyone else does. |
| **Auditor** | An answer that can be checked | One event for each call, with the decision, policy version, and approver. A command verifies that none were altered. |
| **Whoever pays for the risk** | Less standing access over time | A report of what each agent may do against what it did, with the narrower scopes to use. |

This is the approval, from the agent's call to the audit record, on the
[development servers](../README.md#see-it-in-two-minutes):

![A deploy waits, the approver signs in and approves, and the call goes through](images/approval.gif)

Two choices behind that:

- **The safe setting is the default, and the way to relax it is one named
  setting.** An operator reading the configuration can see every protection that
  is off.
- **Everything in the console is a file.** What someone builds by clicking can be
  reviewed in Git and run in CI.

## 4. Decisions and what they cost

| Decision | Instead of | Why | What it costs |
|---|---|---|---|
| A gateway in the path | An SDK in each agent, or a feature of each server | Works with any agent and any server today, and an agent can't skip it | One more thing to run, and a hop on every call |
| Fail closed everywhere | Allowing calls when a part is down | An outage shouldn't be a way past the rules | If policy or the audit log is down, so is the agent |
| Policy as code (OPA) | Roles in a database | Reviewable, testable, and can use facts about the target | People have to learn Rego for anything beyond the settings |
| Hold the call while a person decides | Refuse, and have the agent ask again | No change to agents, and nothing to resume | An open connection, and the client's own timeout applies |
| A signed hash chain for audit | A separate append-only service | Anyone can verify it offline, and nothing else has to run | It proves tampering but doesn't prevent it. The latest position must be kept elsewhere too |
| SQLite for each gateway | A shared database | One file, no other service | One writer, so one replica when records must last |
| Hold tools the server adds or changes | Believe the server each time it connects | A relabelled tool, or a description with instructions in it, would get past every rule | Someone has to look after a server is upgraded |
| Try a policy change on the audit log | Run the draft beside the real policy and log where they differ | An answer now, from calls already made, and gateways never see a draft | It says nothing about calls nobody has made |
| Show agents only the tools they could use | Show all, and refuse | Fewer wasted calls, and less for the model to read | A missing tool doesn't say why; the operator has to look |
| Count each agent's calls in memory | A count shared by all replicas | No store for every call to wait on | With several replicas, an agent can get the limit from each |
| Deny what can't be classified | Assume unlabelled tools are safe | A server can add a tool at any time | Someone has to label tools for servers that don't |

The [decision records](adr/) have the detail and the options turned down.

## 5. Reliability, speed, and operations

**When a part fails**

| If this fails | Then |
|---|---|
| Policy source | Gateways keep the last good policy. One that starts without any doesn't serve. |
| Audit storage | Calls are refused, since they can't be recorded. |
| The credential's token service | The current credential is used until it expires, never after. |
| The notifier (chat) | Calls still wait, and approvers find them on the site. |
| Trace collector | Nothing. Traces are sent in the background. |
| The gateway, during a call | Waiting calls end. Unfinished ones are marked as such at the next start. |

**Speed.** The benchmark in `internal/stack` measures one call over HTTP to a
server that does almost nothing. On a laptop (Apple M1 Pro, 10 cores):

| | One at a time | Ten at once |
|---|---|---|
| Straight to the server | 0.2 ms | 0.17 ms per call |
| Through Writ, with token, policy, and audit | 1.1 ms | 0.38 ms per call (about 2,600 a second) |

So Writ adds just under a millisecond, part of which is the extra hop. The calls
agents make to cloud APIs take tens to hundreds. Run it with
`go test ./internal/stack -run '^$' -bench Call`.

**Running it.** On Kubernetes, a controller runs one gateway for each server:

```mermaid
flowchart LR
    Git["Git"] -- "apply" --> CFG[/"MCPUpstream<br/>WritPolicy"/]
    CFG -- "watched by" --> CT["Controller"]
    CT -- "runs it, and<br/>sends it policy" --> GW["Gateway"]
    GW -- "creates" --> AR[/"AccessRequest"/]
    Site["Approvals site"] -- "the only one<br/>that can decide" --> AR
    GW --> Vol[("Volume:<br/>audit log, keys")]
    GW -- "traces" --> OT["OpenTelemetry"]
```

The slanted boxes are Kubernetes resources. The API server itself refuses a decision that didn't come from the approvals
site, even from a cluster administrator using `kubectl`.

**Testing.** Each guarantee is a readable [scenario](../scenarios/README.md) that
runs in CI and in the lab. Other suites drive the real programs, the images, a
browser, and a cluster.

## 6. From one team to a platform

> **Proposal. None of this part is built.** It is how I would take the design from
> one team running a gateway to a cloud platform offering it to all of its
> customers.

What has to change is mostly ownership. Today one operator trusts one gateway. On
a platform, thousands of organizations each manage their own agents, and none may
ever see or affect another.

### Shape

Split what people manage from what carries calls. The control plane can be down
without stopping agents: gateways keep deciding with the last policy they got.

```mermaid
flowchart LR
    IDP["Customer's identity provider<br/>OpenID Connect or SAML, SCIM"] --> Core
    Agent["Agents and services"] --> GW
    subgraph CP["Control plane"]
        Console["Console and API"] --> Core["Access service"]
        Core --> DB[("Organizations, roles,<br/>agents, policy")]
        Core --> Comp["Policy compiler"]
    end
    subgraph DP["Data plane, one for each region"]
        GW["Gateways"] --> Dec[("Sessions and<br/>waiting approvals")]
        GW -- "events" --> Q["Event stream"]
    end
    Comp -- "signed policy, one for<br/>each organization" --> GW
    GW --> Plat["Platform APIs"]
    Q --> Aud[("Audit store,<br/>read by the console")]
    Q --> Exp["Customer's own<br/>log system"]
```

### Who may do what

Agents become members of an organization in their own right, next to people and
services, instead of borrowing a person's key.

```mermaid
erDiagram
    ORGANIZATION ||--o{ PROJECT : has
    PROJECT ||--o{ ENVIRONMENT : has
    ENVIRONMENT ||--o{ RESOURCE : contains
    ORGANIZATION ||--o{ PRINCIPAL : has
    PRINCIPAL ||--o{ ROLE_BINDING : "is given"
    ROLE ||--o{ ROLE_BINDING : "is used in"
    ENVIRONMENT ||--o{ ROLE_BINDING : "limits"
    ORGANIZATION ||--o{ GUARDRAIL : sets
    PRINCIPAL ||--o{ GRANT : "gets, for minutes"
    GRANT ||--o{ AUDIT_EVENT : explains
    PRINCIPAL {
        string kind "person, service, or agent"
        string owner "the person responsible"
    }
    GRANT {
        string on_behalf_of
        string task
        time expires
    }
    GUARDRAIL {
        string rule "deny, or ask a person"
    }
```

What an agent may do is the overlap of four things, so no one of them can give
too much:

```text
its role in this environment
  ∩ the role of the person it acts for
  ∩ the grant for this task
  ∩ the organization's guardrails
```

- **Roles** cover most customers, with a few built in and no policy language to
  learn. **Guardrails** are the two or three switches an administrator wants
  first, such as "agents ask before changing production".
- **Custom policy** is for the few who need it. It can only narrow.
- **Losing access is immediate.** When SCIM removes a person, their agents' grants
  end with them.

### Keeping customers apart

- The organization comes from the verified token, never from the request. Every
  row, cache key, and policy bundle has it.
- The database enforces it too, with row-level security, so a forgotten `WHERE`
  returns nothing instead of someone else's data.
- Signing keys and audit chains are per organization. One leaked key affects one
  customer, and each can verify its own log.
- Limits are per organization, so one customer's runaway agent doesn't slow the
  rest.
- A test suite tries every API as a member of another organization. A new route
  without a test fails the build.

### What changes from today's design

| Today | On a platform | Why |
|---|---|---|
| SQLite for each gateway | Durable event stream, then a partitioned store | Any gateway can serve any customer. A call still isn't forwarded until its event is accepted by the stream. |
| The call is held while a person decides | The agent gets a request ID and tries again, with holding still there for clients that can't | People take longer than connections last, and gateways need to restart |
| Tokens checked against a local list | Tokens of about five minutes, plus a pushed list of revoked ones | No lookup in another region on each call |
| Policy polled every few seconds | Pushed, with polling as the fallback | Revoking has a time limit to meet |

### Rolling it out

The risk is stopping a customer's deploys. So the first release changes nothing
and shows what it would have done.

```mermaid
flowchart LR
    O["1. Observe<br/>record every agent call,<br/>block nothing"] --> S["2. Simulate<br/>show what the policy<br/>would have stopped"]
    S --> T["3. Enforce for some<br/>new organizations and<br/>those who opt in"]
    T --> E["4. Default<br/>for everyone, announced,<br/>with a way to opt out"]
    T -. "error budget spent" .-> S
    E -. "error budget spent" .-> T
```

- Each stage is a flag for each organization, and going back one takes effect as
  fast as a policy change does.
- Existing API keys keep working. The console shows which of them agents use and
  offers a scoped replacement, and an administrator chooses when to turn the old
  kind off.
- The API is versioned from the first release. Fields are added and never change
  meaning, and new kinds of refusal use the existing error format.

### Knowing whether it works

| Question | Measure | Starting target |
|---|---|---|
| Is it in the way? | Time added to a call, 99th percentile | Under 10 ms |
| Is it up? | Calls decided | 99.99% |
| Is it safe? | Time from revoking to refused everywhere | Under 60 seconds |
| Is it wanted? | Organizations whose agents use scoped tokens instead of full keys | Rising each month |
| Is it usable? | Median time for a person to decide | Under 5 minutes |
| Is it too strict? | Refusals that someone then overrides or opens a ticket about | Falling |

The targets are places to start a conversation with real usage, not results.

### Order of work

1. **Agents as members, with scoped, expiring tokens, and an audit log customers
   can read.** Useful alone, and everything else needs it.
2. **One guardrail:** ask a person before an agent changes production.
3. **The report** of access that is granted and never used, with a button that
   fixes it.
4. **SAML, SCIM, and log export,** which larger customers need before they can
   turn it on for everyone.
5. **Custom policy,** last, once it's clear what the settings can't say.

## 7. Open questions

- **Gateway or built in?** A platform that owns its APIs should enforce access in
  the APIs, so that no path avoids it. A gateway is still the right place for
  other companies' MCP servers, which the customer doesn't control. I'd expect
  both, sharing one policy and one audit log.
- **How much should an approver see?** Enough to decide, without exposing secrets
  to more people. Arguments are redacted by name and by what secrets look like,
  which misses a plain password in unexpected places.
- **When does asking stop working?** People who are asked too often approve
  without reading. The number of requests for each approver should be watched, and
  repeated approvals turned into a rule.
- **Agents that start agents.** A token names one agent and one person. A chain of
  them needs each step recorded, and each able to do less than the one before.

## Read next

[How the code is laid out](architecture.md) · [Threat model](threat-model.md) ·
[Security controls and SOC 2](compliance.md) · [Running a gateway](operations.md)
