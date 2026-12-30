# 8. Resource facts resolved by the gateway; meaning decided by policy

Date: 2026-11-28 · Status: accepted

> **Updated by [ADR 0033](0033-ask-before-looking.md):** nothing is looked up for
> a caller that could never use the tool, and `serviceId` counts only for tools
> that take one. **Updated by [ADR 0038](0038-tool-and-environment-scopes.md):** databases, and
> what logs and metrics are for, are looked up too.

## Context

Policy needs rules like "agents may deploy to staging but not production."
A `trigger_deploy` call carries only `serviceId`. Which environment the
service is in lives in Render. Something has to look it up, and that lookup
must not become a way around policy.

Options:

1. **Static mapping in policy data** (service ID → environment). Simple, but
   wrong as soon as a service is added or moved.
2. **OPA `http.send` from Rego to Render's API.** Puts credentials and
   network calls inside policy, and duplicates what the adapter already does.
3. **The gateway resolves facts (a policy information point) and passes them
   in `input.resources`; policy decides what they mean.**

## Decision

Option 3.

- A `policy.Resolver` per adapter returns `[]Resource` for a call:
  `{type, id, name, environmentId, resolved, error}`. The Render resolver
  reads the call's `serviceId` and calls Render's read-only `get_service`
  with the gateway's credentials. This covers all eleven Render tools that
  take `serviceId`, including every destructive service operation.
- Lookups are cached for 30 seconds. Failures aren't cached and produce
  `resolved: false`. The policy denies writes and destructive calls on an
  unresolved target instead of treating it as unprotected.
- Resolution calls are the gateway's own, not the agent's: they skip policy
  and aren't recorded as agent calls. The agent's audit event records the
  resources its decision considered.
- Policy data maps Render's opaque environment IDs to names
  (`"evm-…": "production"`) and lists `protected_environments`. Destructive
  tools on resources in a protected environment are denied. This mirrors
  Render's own protected environments, which block destructive changes by
  the Developer role, and applies the same idea to agents.

## Consequences

- Policies stay declarative and testable: facts in, decision out.
- A service moved between environments takes up to the cache TTL (30s) to be
  treated differently.
- Each uncached call that targets a service costs one extra upstream read.
- Operators must keep the environment-ID mapping in `data.json` current. An
  unmapped ID still works if listed by ID in `protected_environments`.
- Only `serviceId` is resolved today. Databases (`postgresId`), Key Value
  instances, and blueprints can be added the same way.
