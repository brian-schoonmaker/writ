# 28. A tool keeps the definition someone accepted

Date: 2026-12-26 · Status: accepted

## Context

A server describes its own tools, and Writ believed it each time it connected. A
server that labelled its delete tool read-only got that call past a read-only
token the next time the gateway restarted, with nothing in the log. Descriptions
matter too: agents read them as instructions, so a changed one can steer an agent
that was fine yesterday.

ADR 26 lets an operator set a tool's class, which protects that tool's class and
nothing else about it.

## Decision

- **The gateway keeps an accepted copy of each tool's whole definition** (name,
  description, schemas, labels) in `tools.json`, next to its keys.
- **The first start accepts what the server offers.** Someone chose to connect to
  this server, and asking them to approve forty tools first would teach them to
  say yes without reading.
- **After that, a new or changed tool is held.** Agents don't see it, and calls to
  it are refused with the reason and recorded. Tools that didn't change keep
  working. A tool that goes back to its accepted definition is released.
- **An operator accepts it with `writ tools accept`,** which first shows what
  differs, with invisible characters escaped. The request names the digest of what
  was shown, so a server can't swap the definition in between.
- **The gateway looks when it connects, every minute, and after an approval,**
  before the approved call goes out.
- **The file can come from elsewhere** (`-tools-file`, `toolsConfigMap`), written by
  `writ tools export` and reviewed in Git like policy. It is read again at each
  look, so accepting that way needs no restart.
- **There is no setting to turn it off.** `writ tools accept -all -yes` is the way
  to say "whatever they are", and leaves a record of who said it.

Turned down: checking on every call. It costs a round trip each time, and a server
that wants to lie can answer the check honestly and then do something else.

## Consequences

- This compares what a server says, not what it does. A tool that behaves
  differently under the same definition isn't noticed.
- When a server is upgraded, someone has to look before agents can use what
  changed. If a changed tool is one Writ itself uses to look up a target (Render's
  `get_service`), destructive calls are refused until then as well.
- On Kubernetes without `storage` or `toolsConfigMap`, the file goes with the pod
  and each new pod accepts what it finds.
- An SDK update that adds a field to tool definitions can make unchanged tools
  look changed, once.
