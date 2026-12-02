# 20. The scenario lab: scenarios as files, sandboxed gateways, an API-first web console

Date: 2026-12-01 · Status: accepted

## Context

People evaluating or operating Writ need to try different setups (policies,
agents and their scopes, approval rules, upstreams) and see exactly what
Writ does under each. The demo (ADR 0018) tells one fixed story. What's
needed is a working front end for building and running scenarios. It starts
on a developer's machine and may later ship with production deployments.

## Decision

- **Scenarios and setups are files.** A `Setup` declares a gateway:
  - its upstream (`render-sim` or `fake` today);
  - its policy (Writ's embedded Rego, with settings merged over the
    defaults);
  - its agents and their grants;
  - its approval timeouts.

  A `Scenario` is a list of steps with expectations: call a tool as an
  agent, approve or deny as a named person, revoke a token, verify or tamper
  with the audit log, or wait. Files are YAML with
  `apiVersion: writ.dev/v1alpha1` and are strictly parsed (unknown fields
  are errors), so the format can evolve with versions. The UI edits these
  files and never keeps hidden state, so everything built in the UI can be
  reviewed, shared, and run in CI.
- **One engine** (`internal/lab`) runs them. `writ scenario run` uses it
  from the command line and CI, and the lab API and web console will use the
  same engine. Results are JSON-ready structs: per-step status, every
  expectation (want vs. got), the call's sealed audit event, and the
  approver policy's reasons.
- **Every run gets a sandbox.** That's a real gateway built with the same
  pieces as `writ serve`:
  - identity;
  - embedded OPA;
  - the approval queue;
  - the signed, hash-chained audit log;
  - tracing middleware;
  - the same MCP HTTP handler, now `Gateway.HTTPHandler`, shared with
    `writ serve`.

  It runs in front of an in-process upstream on loopback ports, in a
  temporary directory. Runs never touch the repository's policy or a running
  server, need no Docker, take tens of milliseconds, and can run in
  parallel.
- **Approvals in scenarios go through the approver policy**, as on the
  approvals site, so the two-person rule and approver lists are testable.
  They're recorded as `via: lab`, distinct from SSO and admin decisions.
- **The web console** (slices 17 to 19) will be React and TypeScript, built
  with Vite into static files embedded in the Go binary. Users run one
  binary; only front-end development needs Node. It talks only to a
  versioned HTTP API (`/api/v1`, described by an OpenAPI document, with
  server-sent events for live runs), so:
  - the UI can grow without touching the gateway;
  - other clients (scripts, CI) can use the same API;
  - production use means adding sign-in (the approvals site's OIDC) and
    authorization to the API, without rewriting the UI.

  On a developer's machine the API binds to localhost only.

## Consequences

- The demo's story, and each guarantee in the threat model, can be
  regression tests: `scenarios/` runs in `go test` and in CI.
- Sandboxes support only in-process upstreams for now. Real upstreams
  (e.g. Render with a real key) need opt-in credentials handling and are
  left for later.
- A scenario's policy is Writ's Rego plus settings. Custom Rego per setup
  is a natural extension (`policy.rego`), left for when the console has a
  Rego editor.
- Calls that wait for a human complete their step once the approval
  request exists, unless the step expects how the call ends. A later
  approve or deny step finishes it, so scenarios never stall until a
  timeout by accident.

## Update (slice 18)

The console is built (`make lab-ui`, or the Dockerfile's Node stage) rather
than committed; a binary built without it serves the API and a page
explaining how to build the console. It uses TypeScript 5.9, because
openapi-typescript needs the compiler API that TypeScript 7 doesn't expose.
