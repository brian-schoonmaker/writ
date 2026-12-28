# 32. All of Writ is open source

Date: 2026-12-27 · Status: accepted · Supersedes [ADR 0004](0004-open-core-licensing.md)

## Context

ADR 0004 kept room for a commercial edition: features for whole organizations
would live in a private repository, and contributors would sign an agreement (a
CLA) letting the maintainer sell their work too. Nothing here ever depended on it.
What the plan did was make people wonder what is held back, and keep contributions
closed until there was a CLA.

## Decision

- **Everything is Apache-2.0,** in this repository. There is no commercial edition,
  and no feature is left out to be sold.
- **Contributions are welcome under the same license,** as its section 5 says.
  There is no CLA: people keep their copyright.
- **What Writ takes on is decided by whether it fits and can be maintained,** not by
  the size of the organization it serves.

Turned down:

- *AGPL-3.0.* It would make those who host a changed Writ share their changes, but
  many companies don't allow it, and a gateway is only useful where it can be run.
- *Keeping a CLA just in case.* It asks for trust to protect a plan that's gone.

## Consequences

- Anyone may host or sell Writ without giving anything back.
- Without a CLA, changing the license later takes every contributor's agreement.
- Views across several gateways, SSO for the dashboard, and the platform in
  [the design](../design.md#6-from-one-team-to-a-platform) aren't built, but nothing
  rules them out any more.
