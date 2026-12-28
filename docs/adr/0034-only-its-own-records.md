# 34. The gateway vouches only for its own records

Date: 2026-12-28 · Status: accepted

## Context

A security review looked at what someone could make the audit log say.

- Events are signed when a call finishes ([ADR 0019](0019-hardening.md)). Those a
  stopped gateway left open are signed when it starts again, whatever they say. So
  anyone who could write the file, but not sign, could add an event with "approved
  by Bob" while the gateway was stopped, and get a real signature for it.
- A caller without a token could fill the disk: every refused call was recorded,
  with a tool name of up to 4 MB.
- Secrets were found by the name of the argument only. A password in a connection
  string, or in a request body passed as text, was stored and shown to approvers.
- Tool and client names went to terminals and approval pages as they were, with
  escape sequences and characters that hide or reorder text.

## Decision

- **An event is signed when the call starts, too.** The signature covers every
  field and the event's ID, and has a prefix of its own, so it can't be passed off
  as the final one. At startup, an open event without a valid one is sealed with the
  outcome `unverified`. `writ audit verify` reports it, and reports and replays
  leave it out. It isn't deleted: that it's there is worth knowing.
- **When a call finishes, all of the event is written again** from what the gateway
  has in memory, so changes made to the file meanwhile don't get signed.
- **A caller over its limit gets one event a minute,** with how many more were
  refused since the last. Nothing that went ahead is ever left out.
- **New sessions are limited like calls,** and close after an hour without requests.
- **Secrets are also found by shape:** passwords in URLs and `password=…`, private
  keys, `Bearer` and `Basic` headers, JWTs, and tokens with a known prefix. JSON
  inside text is searched by name. Only the secret is replaced, and approvers are
  told where.
- **Text from outside is escaped when it's shown,** not when it's stored: whole
  pages on the approvals site, and each value in the `writ` commands. The log keeps
  what was really sent.

## Consequences

- One more signature and update for each call.
- A log with an `unverified` event fails verification from then on, as with any
  other tampering. So does one from 0.1.1 or older that had a call in progress when
  its gateway stopped, because those weren't signed at the start.
- The tool names in most of a flood's calls aren't kept, only their number.
- A plain password in a SQL statement or a sentence is still stored.
- Someone who copied the file while a call was running can put that event back as
  it was at the start. That removes the finished one, which breaks the chain, unless
  it was the newest; a head kept elsewhere shows that.
