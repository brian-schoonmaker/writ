# 25. Real MCP servers in the lab

Date: 2026-12-25 · Status: accepted

## Context

The lab could only run scenarios against two simulators, so nobody could try
Writ in front of the MCP servers they use. Two things stood in the way:

- A real server may be a command, and usually needs a credential. If a setup
  could hold either, anyone who can edit one could run programs on the lab's
  machine, or send the lab's credentials to a server of their own.
- Asking a person for approval only happened in protected environments, which
  need a target lookup that only the Render adapter has.

## Decision

- **Commands and credentials are the operator's.** They're listed in a file
  named when the lab starts (`-servers`), and setups refer to them by name.
  Anything missing from the machine stops the lab at startup.
- **Servers can also be used by URL.** A token for one is typed in the console
  and kept in memory for that exact URL. With sign-in this is off by default
  (`-allow-urls`), since it makes the lab connect wherever an editor says.
- **Real servers are read-only by default.** That's the ordinary policy setting,
  `mode`, with a different default, and not a second switch: the setup file
  shows it, and removing it means read-only again.
- **Approval by tool class.** `approval_classes` on an upstream lists classes
  of tool that a person must approve. It's part of the gateway's policy, so
  `writ serve` and the `WritPolicy` resource (`approvalClasses`) have it too. A
  class it doesn't know denies every call, so a typo can't lift it.

## Consequences

- A setup that uses `kind: server` only works in a lab whose file lists that
  server. Elsewhere it's valid, with a warning.
- Redirects aren't followed, since the credential goes with every request.
- Connection errors name the kind of failure and leave the rest in the lab's
  log, because the server's words or its URL can hold a secret.
- Many servers don't annotate their tools, and Writ denies those tools. The lab
  shows them as unknown. Saying what they do came later (ADR 26).
