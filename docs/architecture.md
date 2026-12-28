# How Writ is put together

One gateway stands between AI agents and one MCP server. Everything else in this
repository configures it, watches it, or tries it out.

```mermaid
flowchart TB
    Agent["Agent"] --> GW
    Browser["Approver's browser"] --> Web["approvalweb"]
    CLI["writ commands"] --> Admin["adminapi"]
    subgraph Serve["writ serve, assembled by internal/stack"]
        GW["gateway"] --> ID["identity"]
        GW --> AU["audit"]
        GW --> PO["policy"]
        GW --> AP["approval"]
        GW --> UP["upstream<br/>+ render"]
        Web --> AP
        Admin --> ID
        Admin --> AP
        Admin --> AU
    end
    UP --> Server["MCP server"]
    Lab["The lab: lab, labapi, web/lab"] -- "starts a sandboxed one<br/>for each run" --> Serve
    Ctl["controller"] -- "runs one for<br/>each server" --> Serve
```

[The design doc](design.md) has the reasons behind this, and more diagrams.

## What happens to a call

1. **Identity.** The agent's token is checked: who it is, for whom it acts, and
   its scopes (`internal/identity`).
2. **Audit.** The call is recorded before anything else happens to it. If it
   can't be, it stops here (`internal/audit`). So does an agent that is over its
   call limit.
3. **Class and target.** Is the tool a read, a write, or destructive
   (`internal/policy`)? For Render, which service and environment does it touch
   (`internal/render`)?
4. **Policy.** The Rego rules in `policies/` allow it, deny it, or ask for a
   person. What they can't classify, they deny.
5. **Approval.** The call waits for someone the policy trusts
   (`internal/approval`). Then the token, target, and policy are checked again,
   since time has passed.
6. **Forward.** The gateway adds the upstream credential and sends the call on
   (`internal/upstream`), and the audit event is completed, chained, and signed.

When an agent asks which tools there are, the gateway leaves out those that policy
would refuse whatever the arguments, and those waiting for an operator to accept.

`internal/gateway` runs these steps and `internal/stack` assembles them. Both
`writ serve` and the lab use that same assembly, so what the lab shows is what a
deployed gateway does.

## Programs

| Program | For |
|---|---|
| `writ` | Everything an operator uses: the gateway (`serve`), its admin commands, policy tools, and the lab. |
| `writ-controller` | Runs gateways on Kubernetes. |
| `writ-dev` | Development only: an MCP client, simulated servers, a sign-in page, and an inbox. |

## Where things are

| Path | What |
|---|---|
| `internal/gateway`, `stack` | The path above, and putting it together |
| `internal/upstream` | Connecting to MCP servers over HTTP or stdio, and their credentials |
| `internal/toolpin` | The tool definitions an operator has accepted |
| `internal/visible` | Shows text from outside with its invisible and control characters escaped |
| `internal/render` | What Writ knows about Render: tool classes and environments. `tools/rendercatalog` generates the tool list from Render's source |
| `internal/policy`, `policies/` | The OPA engine and bundles; the rules, their tests, and the default settings |
| `internal/identity` | Agent tokens |
| `internal/audit`, `privilege` | The audit log, and the least-privilege report made from it |
| `internal/replay` | Asking a changed policy about past calls |
| `internal/approval`, `approvalweb`, `notify` | Waiting calls, the site where people decide, and messages about them |
| `internal/oidc`, `websession` | Browser sign-in, for the approvals site and the lab |
| `internal/adminapi` | The operators' API |
| `internal/telemetry` | OpenTelemetry traces |
| `api/`, `internal/controller`, `deploy/k8s` | Kubernetes: the resources, the controller, and the manifests |
| `internal/exchange`, `k8sauth`, `k8sapprove`, `k8sapi` | Kubernetes: tokens for workloads, and approvals as objects |
| `internal/lab`, `labapi`, `labui`, `web/lab` | The lab: its engine, HTTP API, and console (React) |
| `scenarios/` | The lab's examples, which are also regression tests |
| `internal/webui`, `httpx` | The look every site shares, and small HTTP helpers |
| `internal/devidp`, `fakeupstream`, `rendersim` | The stand-ins behind `writ-dev`, the lab, and the tests |
| `internal/e2e`, `test/` | Tests of the Docker setup and of Kubernetes, and what they share |
| `Dockerfile`, `docker-compose.yml`, `deploy/` | The images, and the servers `make start` runs |

Where a test belongs is in [CONTRIBUTING.md](../CONTRIBUTING.md#tests). Why
things are the way they are is in the [decision records](adr/), which are kept as
written: some describe commands that later ones replaced.
