# 27. The lab is how people try Writ

Date: 2026-12-26 · Status: accepted

## Context

There were four ways to see Writ work: a scripted walkthrough (`make demo`),
a Render Blueprint for a public demo, the scenario lab with its guided tour,
and make targets that ran single programs. Each needed its own policy
settings, tests, and documentation, and a newcomer had to choose. The lab
came last and does what the others did, with calls people can change.

## Decision

- **The lab replaces the demo and the Blueprint.** `make start` runs it in
  Docker, next to a gateway for trying a real agent.
- **The Docker servers ask a person about production deploys**
  (`deploy/opa/simulators.json`), so approvals work without editing policy.
  `policies/writ/data.json` still refuses them.
- **One simulated gateway in Docker, not two.** The generic fake server had a
  gateway of its own. The lab uses that server in its own process, and
  `gateway-files` shows the generic adapter with a real third-party server.
- **The wiring keeps a test.** Only the demo's test covered the gateway,
  inbox, sign-in, and approvals site together in Docker; `test/compose` now
  checks that itself.

## Consequences

- There's no public demo to deploy to a host. The lab can run behind sign-in
  ([docs/lab.md](../lab.md)).
- Ports 8090, 8790, and 9790 are free.
