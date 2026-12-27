# 31. Try a policy on past calls

Date: 2026-12-26 · Status: accepted

## Context

A policy change could be tested against cases someone thought of, or one call at a
time (`writ policy eval`). Neither says what it does to the agents that are working
today, and people keep rules loose when they can't tell what tightening them
would break.

## Decision

- **`writ policy replay` asks a policy directory about the calls in a gateway's
  audit log,** and shows those that would come out differently: allowed, needing
  approval, or denied.
- **It runs where the policy is being edited** and only reads from the gateway. The
  gateway never sees an unfinished policy.
- **It compares with what happened,** as the audit log has it. The policy that
  decided a call then may be older than the one in use now.
- **Each call is decided as it was made:** the same class, targets, and arguments,
  what its token granted, and the time of the call.
- **What can't be known is counted, not guessed:** calls no policy decided, tokens
  no longer on record, and arguments the log hides or shortens.

Turned down:

- *Running a second policy in the gateway and logging where it disagrees.* It sees
  everything, but only from now on, and every gateway has to carry the draft.
- *Storing what each token granted in the audit log.* The token records have it.

## Consequences

- It says nothing about calls agents didn't make, so policy tests are still needed.
  Agents may also behave differently once they are refused.
- Targets are as they were. A service that has moved to another environment is
  judged by where it was.
- Who may approve, limits, and held tools aren't replayed.
- Without the token records (`tokens.db`), only calls without a token can be.
