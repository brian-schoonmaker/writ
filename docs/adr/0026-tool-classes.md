# 26. Operators say what unlabelled tools do

Date: 2026-12-25 · Status: accepted

> **Updated by [ADR 0028](0028-pinned-tools.md):** a tool whose definition changes
> is held until an operator accepts it.

## Context

Policy reasons about a tool's class: read, write, or destructive. For most
servers that comes from the MCP annotations they publish. Many publish none,
so all their tools were unknown and always denied, and those servers couldn't
be used through Writ at all. Others label a tool wrongly. ADR 2 meant
operators to be able to override a class in config; ADR 11 left it for later.

## Decision

- **A class per tool name, set where the upstream is set**: `toolClasses` on a
  lab setup's `upstream` and on `MCPUpstream`, and `writ serve
  -upstream-tool-class NAME=CLASS`, once per tool.
- **It belongs to the upstream and not to the policy settings.** What a tool
  does is a fact about the server; policy decides what's allowed. The class is
  also needed before policy runs: the Render adapter treats a destructive call
  that names no target as an unknown target. Approvals, the audit log, and
  custom policies all see the same class with nothing to change in them.
- **It wins over the server's label in both directions.** The operator is
  trusted and the server may not be. The lab points out an answer that allows
  more than the label does.
- **Unknown is still denied.** There's no setting for "treat the rest as
  read", since a server can add a tool at any time.
- **Mistakes don't pass quietly.** A class other than the three stops the
  gateway at startup, fails the setup, and is refused by the CRD. A name the
  server doesn't have is logged by the gateway and shown in the lab.

## Consequences

- A tool is trusted by name. If a server changes what a tool does and keeps
  the name, the class is out of date; the same goes for its own labels.
- Changing a class restarts the gateway, unlike a policy edit.
- In the lab, pointing a setup at another server drops its tool classes, as it
  does permission to change things.
