# 23. Safe defaults: a policy, a token, and this machine only

Date: 2026-12-25 · Status: accepted

> **Updated by [ADR 0027](0027-the-lab-shows-writ.md):** only Docker Compose
> still uses `simulators.json`, which now also holds production deploys for
> approval.

## Context

Writ's defaults were the development setup's. `writ serve` without
`-policy-config` logged a warning and forwarded every call. The policy in
`policies/` took calls without a token, and it is also what the image and
`make render-real` use, so anyone who could reach that gateway used the real
Render key. Docker Compose published the agent ports on every interface.

## Decision

- **`writ serve` needs `-policy-config`.** Running without policy is still
  possible, for debugging a connection, but has to be said: `-no-policy`.
- **`policies/writ/data.json` requires a token.** Setups where every upstream
  is a simulator or a sandbox opt out with `deploy/opa/simulators.json`:
  Docker Compose, `make gateway`, and the public demo in `render.yaml`.
- **`writ policy build` and `serve` take `-settings FILE`**, merged over
  `data.json` the way scenario setups already are. A deployment says only what
  differs, so the rest can't drift from the defaults.
- **Local servers listen on loopback**: every Compose port, the Makefile
  targets, `writ policy serve`, and `writ-dev`.
- **`writ policy eval` asks as an agent with every scope** (`-scope` narrows
  it), since "may this happen at all?" is the usual question. `-anonymous`
  asks about a call without a token.
- **A denial never depends on its message.** In Rego, a rule that reads an
  undefined value doesn't fire. The protected-environment rule read the
  service's name for its message, so a service without a name could be
  deployed to production. Messages now tolerate missing facts, and settings
  the rules can't read (a string where a list belongs) deny every call.
- **CI runs `make vuln`** (govulncheck and `npm audit`).

## Consequences

- A `writ serve` command without either flag stops at startup, and gateways
  using this repository's policy start refusing calls without a token.
- Another machine can't reach the Compose servers without editing the ports.
- CI can fail on an unchanged commit when a vulnerability is published.
