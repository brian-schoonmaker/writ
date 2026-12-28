# Security policy

Writ decides what AI agents may do to real infrastructure, so a way around it
matters. Thank you for looking.

## Reporting a vulnerability

**Please don't open a public issue or pull request for it.** Report it
privately on GitHub: the repository's **Security** tab, then
**[Report a vulnerability](https://github.com/brian-schoonmaker/writ/security/advisories/new)**.

If that isn't available to you, open an issue that says only that you'd like
to report a vulnerability, without any details, and we'll arrange a private
channel.

It helps to include:

- the version you tested (`writ version`), or the commit
- the setup: policy settings, `writ serve` flags, Docker or Kubernetes
- the steps to reproduce it. A [scenario file](scenarios/README.md) or a
  failing test is ideal.
- what an attacker gains, and what they need to have first

Leave out real credentials and other people's data. The simulators
(`make start`) are enough to show most problems.

Writ is a small project and can't promise a response time or pay a bounty.
Please give us a chance to fix the problem before you publish it. We'll credit
you in the advisory unless you'd rather we didn't.

## Supported versions

Fixes go into a new release. Only the latest
[release](https://github.com/brian-schoonmaker/writ/releases) and `main` are
supported.

## What counts

The [threat model](docs/threat-model.md) says what Writ protects, and from
whom. These are the kinds of problem we most want to hear about:

- a call that reaches the upstream although policy denies it, or that differs
  from the one policy or an approver saw
- approving a call without being an allowed approver, or approving your own
- forging, widening, or reusing an agent token, or using a revoked one
- reaching the admin API without its token
- an upstream credential, signing key, or token showing up in a response, log,
  trace, or audit event
- changing the audit log without `writ audit verify` noticing

These are known or intended, and not vulnerabilities by themselves:

- anything listed under
  [residual risks](docs/threat-model.md#residual-risks). A way to make one
  worse than described is worth reporting.
- the development setup: `docker-compose.yml`, the simulators, and `writ-dev`
  use published secrets, let anyone sign in, and accept calls without a token.
  They listen on this machine only and must not hold real credentials.
- what follows from `-no-policy` or `allow_anonymous: true`, which turn
  protections off on purpose
