# 24. Upstream processes, approval requests, and error text

Date: 2026-12-25 · Status: accepted

## Context

Three places gave out more than they needed to:

- An upstream started with `-upstream-cmd` inherited the gateway's whole
  environment, including the OIDC client secret, webhook URLs, and any other
  upstream's key. Only `WRIT_ADMIN_TOKEN` was removed.
- Anyone who could sign in to the approvals site could read every request:
  the agent, the target, and the arguments. Only deciding was limited to
  approvers. With a company-wide identity provider, that's everyone.
- The audit log never stores results, but did store the first 300 characters
  of an upstream's error, which can quote a connection string or a record.
  Connection errors also named the upstream's URL, whose query can hold an
  API key, and agents were shown them.

## Decision

- **An upstream process gets a short list of variables**: `PATH`, `HOME`,
  `USER`, `LOGNAME`, `SHELL`, `TERM`, `TMPDIR`, `TZ`, `LANG`, and `LC_*`.
  `-upstream-env NAME,NAME` passes more, by name. Naming one that isn't set
  stops the gateway at startup.
- **Only an upstream's approvers see its approval requests.** The site asks
  the rule that already guards the dashboard, `data.writ.dashboard.decision`,
  once per upstream. If it's missing or fails, nobody sees them. An approver
  the two-person rule stops from deciding can still look.
- **The audit log says that an upstream failed, not what it said**: the
  outcome, plus the size of a tool error, the JSON-RPC code, or the kind of
  connection failure. Lookups made for policy do the same, because their
  errors reach denials and approval requests. Agents still get the upstream's
  own errors in full, as they do results, but not the gateway's connection
  errors. There's no option to keep the text: a setting that puts secrets in
  a log is easy to leave on.

## Consequences

- A `-upstream-cmd` server that reads its key from the environment stops
  working until the key is named in `-upstream-env`.
- A custom policy bundle needs the dashboard rule, or its approvers can't
  open requests.
- The audit log alone no longer explains a failed call. Connection and
  protocol errors are in the gateway's own log, in full, so that log needs
  protecting. Tool errors are only seen by the agent.
- Audit events recorded before this change keep their error text. Removing it
  would break the hash chain.
- A child process runs as the gateway's user, so it can still read the
  gateway's files and, on Linux, the environment it started with in `/proc`.
  Run a server you don't trust in its own container and use `-upstream-url`.
