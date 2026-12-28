# 33. Refuse before looking anything up

Date: 2026-12-27 · Status: accepted

## Context

The gateway looked up what a call acts on, then asked policy. So a caller without
a token could have the gateway use its credential, and read about the target in
the denial. The lookup also took the agent's word for which argument names the
target, and an upstream the settings didn't list had no protection at all.

## Decision

- **Policy is asked first whether the caller could use the tool at all,** with the
  rule that decides which tools it's shown ([ADR 0030](0030-agents-see-their-tools.md)).
  If not, the call is denied without a lookup. If that rule can't answer, the
  gateway looks the target up and decides as before.
- **The audit log says when a target wasn't looked up.** `writ policy replay` counts
  those calls as incomplete, since nobody knows what they would have acted on.
- **A Render call's `serviceId` counts only if the tool takes one,** according to the
  catalog. Otherwise a destructive call has an unknown target, which is denied.
- **An upstream the settings don't list is denied.** `default_mode` is for those
  listed without a mode. The gateway logs an error at startup but keeps running:
  on Kubernetes it can start before its policy arrives.
- **Redirects are followed only within the upstream's own origin.** Many servers
  redirect `/mcp` to `/mcp/`; another host would get the credential.

Turned down: refusing every argument a tool doesn't declare. Servers often leave
arguments out of their schemas, so it would break calls that work.

## Consequences

- Each call that needs a lookup asks policy twice.
- Before upgrading, every gateway's `-upstream-name` has to be in the settings.
- A new Render tool that takes a `serviceId` is denied, if it's destructive, until
  the catalog has it (`make render-catalog`).
- On Kubernetes, the controller's built-in policy lists no upstream, so gateways
  deny every call until there is a `WritPolicy`.
