# 38. Scopes for one tool, and for one environment

Date: 2026-12-29 · Status: accepted

## Context

A scope covered every tool of a class on an upstream ([ADR 0010](0010-agent-identity.md)).
An agent that needed to read logs got `render:read`, and with it could query any
database. Policy could forbid that, but only for everyone or with custom Rego.

## Decision

- **A scope can name a tool,** `<upstream>/<tool>`, **and any scope can end in
  `@<environment>`.** The `/` keeps a tool called `read` apart from the class. Existing
  scopes mean what they did.
- **Scopes add up, each on its own.** A call needs its tool covered, and everything it
  touches in an environment where the tool is covered. One scope's environment doesn't
  extend another's.
- **An unknown target isn't in any environment.** Under an `@` scope, a call that names
  no target, or one that couldn't be looked up, is denied, reads included.
- **Scopes only limit.** Naming a tool doesn't skip protected environments, read-only
  mode, approval, or classification.
- **The core knows tools and environments, not Render.** What a call touches comes from
  the upstream's resolver ([ADR 0008](0008-resource-resolution.md)). Render's now covers
  databases, Key Value stores, and what logs and metrics are for. It looks up at most 20
  targets of a call, since the agent chooses how many to name.
- **The report** keeps environments when it suggests narrower scopes, counts a tool that
  was granted and never used as too much, and lists what each agent would need to keep
  only the tools it used.

Turned down: a separate field in the token for limits. A policy bundle older than the
gateway would ignore it and allow more than the token says. It doesn't recognize the new
scopes, so it denies. Also turned down: roles kept in the policy, with tokens that name
one. What a token allows would change after it was issued, and the audit log would have
to say which version of the role applied.

## Consequences

- Custom policy bundles have to be built again before the new scopes work.
- An agent limited to one environment usually needs a tool that lists things, which has
  no target. It has to be granted without an environment, and shows all of them.
- For servers without a resolver, `@` scopes deny every call. Scopes for tools work.
- A workload that was granted a class can't exchange its token for one of that class's
  tools, because the exchange doesn't know what class a tool has.
- Reading logs or metrics costs a lookup the first time, and again when the cached answer
  expires.
