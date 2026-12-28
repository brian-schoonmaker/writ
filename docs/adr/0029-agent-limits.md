# 29. Each agent has a limit

Date: 2026-12-26 · Status: accepted

## Context

An agent stuck in a loop could send calls as fast as the server took them. Worse,
it could fill the approvals page and chat with requests. People who are asked too
often stop reading and press approve, so a flood is also a way around approval.

## Decision

- **Calls: 300 a minute** (`-agent-calls-per-minute`). They may come all at once,
  and the allowance refills steadily. Every call counts, refused ones too.
- **Waiting approvals: 10 at a time** (`-agent-waiting-approvals`). A decision or
  expiry frees the place. Giving up doesn't: the place is held until the request
  would have expired, or an agent could ask, hang up, and ask again.
- **Both are on by default,** far above what an agent doing its job needs.
- **They're counted for an agent and the person it acts for,** whatever token or
  session it uses, since an agent can have many. Callers without a token can't be
  told apart, so they share one count.
- **Refusals are audited** like any other call, and tell the agent when to try
  again.

Turned down:

- *Limits in the Rego policy.* Policy decides one call from its facts and keeps no
  counts, which makes it easy to test. Limits need state.
- *A shared count for all replicas.* It needs a store that every call waits for.

## Consequences

- Counts are in memory. A restart clears them, and with several replicas an agent
  can get the limit from each.
- A limit is the same for all of a gateway's agents. Give one that needs more a
  gateway of its own.
- An agent whose client gives up sooner than people decide can use up its places
  by retrying. The fix is a longer timeout in the client.
- A refused call still writes to the audit log, so a flood still grows it. (Later:
  one a minute with a count, [ADR 0034](0034-only-its-own-records.md).)
