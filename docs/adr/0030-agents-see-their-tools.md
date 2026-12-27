# 30. Agents see only the tools they can use

Date: 2026-12-26 · Status: accepted

## Context

Every agent was shown every tool, and learned which ones it couldn't use by being
refused. That wastes calls and room in the model's context, and leads agents to
plan around tools they'll never get to run.

## Decision

- **A tool is left out if policy would deny every call to it:** the token's scopes
  don't reach it, the upstream is read-only, or nobody has said what it does.
- **Tools that some calls may use are shown,** such as a deploy that is refused
  only in production. So are tools that need approval.
- **Policy decides.** `policies/writ/tools.rego` asks the rules for calls about each
  tool, with no arguments or targets, so the two can't drift apart. Operators can
  change it.
- **This isn't the protection.** A tool that isn't shown can still be called, and
  is refused and audited as before. So if policy can't answer, for example because
  the bundle is older than this rule, all tools are shown and the log says so.
- **The list is marked private,** since MCP lets caches share lists otherwise.

Turned down: filtering by scope in the gateway. It's quicker to write, but would
copy rules out of the policy and miss any that an operator adds.

## Consequences

- Without a valid token an agent sees no tools, which can look like a broken
  server. The gateway logs who was shown nothing, and why.
- Agents aren't told when a policy change alters their list. They see it the next
  time they ask, and calls follow the new policy meanwhile.
- A rule that denies calls for lacking an argument would hide its tool from
  everyone, unless `tools.rego` exempts it.
- `writ tools list` still shows an operator everything.
