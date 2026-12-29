# 37. Calls that need approval must say whom the agent acts for

Date: 2026-12-28 · Status: accepted

## Context

The person an agent acts for can't approve its calls
([ADR 0014](0014-approver-experience.md)). But a token didn't have to name that
person, and then the rule was skipped without saying so: whoever was behind the agent
could approve their own request if they were on the approver list. Tokens from
[ServiceAccount exchange](0013-workload-identity.md) never named anyone, so on
Kubernetes the rule didn't apply to workloads at all.

## Decision

- **Such a call is denied at once.** When policy would ask a person, and the token
  names nobody or there is no token, the answer is a denial that says why. It doesn't
  wait, since nobody could approve it.
- **The approver policy refuses too,** for a policy that still sends such a request.
- **`serviceAccountGrants` can name the person,** with `onBehalfOf`. The gateway puts
  it in the tokens it exchanges. The workload can't choose it.
- **Calls that need no approval are as before.** An agent that acts for nobody can
  still do whatever its scopes and the policy allow.

Turned down: letting anyone on the approver list approve when nobody is named, with a
warning on the page. The person who should be stopped is the one who'd read it.
Also turned down: a setting to allow it. Naming a person is as easy as changing a
setting, and the audit log then says who answers for the agent.

## Consequences

- On Kubernetes, a grant without `onBehalfOf` stops getting approvals after an upgrade,
  until someone adds it.
- An agent that runs on its own, such as a nightly job, needs a person who answers for
  it.
- An agent that acts for nobody isn't shown tools that always need approval
  ([ADR 0030](0030-agents-see-their-tools.md)).
- Writ believes the name it's given. Whoever issues tokens, or may write an
  `MCPUpstream`, could name someone else and approve the call themselves.
