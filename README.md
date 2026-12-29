# Writ

**Scoped, short-lived, auditable access for AI agents.**

Writ is a gateway between AI agents and the MCP servers they operate. Agents get
short-lived credentials that say what they may do, for whom, and until when.
Every tool call is checked against policy, risky calls can wait for a person, and
everything is recorded. The real credentials stay in the gateway and never reach
the agent.

It works in front of any MCP server, and knows more about
[Render's](https://render.com/docs/mcp-server): which environment a service is
in, so agents can deploy to staging but not to production.

> **Status:** early development. Until 1.0, flags and file formats may change
> from one release to the next; the [changelog](CHANGELOG.md) says how.

![The lab's guided tour](docs/images/lab-tour.png)

## See it in two minutes

With Docker (Compose v2), curl, and Go 1.21+ (`go` downloads the pinned
toolchain by itself):

```sh
make start    # offline servers: nothing to sign up for or pay for
```

Open the lab at http://localhost:8804, sign in as bob@example.com, and take the
**Tour**. It shows what Writ does with each kind of call: scoped agent tokens,
policy decisions, human approval, and the audit log. Then run any scenario, or
build your own.

To see an agent's call wait for you, ask for a production deploy:

```sh
make build
TOKEN=$(./bin/writ token issue -agent deploy-bot -for alice -scope render:destructive -q)
./bin/writ-dev call -timeout 5m -url http://localhost:8791/mcp -token "$TOKEN" \
  trigger_deploy '{"serviceId":"srv-sim-prod-api"}'
```

It waits. Open the inbox (http://localhost:8797, where Slack would be), follow
the link, sign in as bob@example.com, and approve: the deploy goes through. The
dashboard (http://localhost:8795/dashboard) shows the call, and so does
`./bin/writ audit tail -url http://localhost:9791`.

![A deploy waits, the approver signs in and approves, and the call goes through](docs/images/approval.gif)

Stop the servers with `make stop`. `make reset-data` also deletes their data.

## What's running

| Server | URL | What it is |
|---|---|---|
| Lab | http://localhost:8804 | Try policies and scenarios, each in its own sandbox |
| Render gateway | http://localhost:8791/mcp | Writ in front of a simulated Render |
| Files gateway | http://localhost:8793/mcp | Writ in front of the official filesystem MCP server |
| Approvals | http://localhost:8795 | Requests to approve, and the dashboard |
| Inbox | http://localhost:8797 | The messages Slack would get |
| Traces | http://localhost:16686 | Every call, in Jaeger |

To use a gateway from an MCP client such as Claude Code:

```sh
claude mcp add --transport http writ-local http://localhost:8791/mcp
```

These servers hold made-up data, so they take calls without a token and let you
sign in as anyone. They listen on this machine only. Edit
`policies/writ/data.json` to change the rules; gateways pick it up in seconds.

## Use it with your own MCP server

- **Get Writ:** download the archive for your system (macOS or Linux) from the
  [latest release](https://github.com/brian-schoonmaker/writ/releases/latest).
  It has the `writ` program and the policies and scenarios to start from.
- **Try it first:** run `./writ lab` in the unpacked folder, and open
  http://localhost:8799. Point a setup at your server and see how Writ would
  treat each of its tools. See [the lab](docs/lab.md#testing-your-own-mcp-servers).
- **Run a gateway:** see [Running a gateway](docs/operations.md), which covers
  tokens, policy, approvals, the audit log, and Kubernetes.
- **Real Render:** [create an API key](https://render.com/docs/api-keys) with only
  the permissions your agents need, `export RENDER_API_KEY=rnd_...`, then
  `make render-real` serves it on http://localhost:8792/mcp.

## Documentation

| | |
|---|---|
| [The lab](docs/lab.md) | Trying setups, scenarios, and real servers; sharing it with a team |
| [Scenario files](scenarios/README.md) | The format, and running them in CI |
| [Running a gateway](docs/operations.md) | Every flag, what to watch and back up, Kubernetes |
| [Design](docs/design.md) | The problem, the decisions and what they cost, and how it would grow to a platform |
| [Architecture](docs/architecture.md) | What happens to a call, and where the code is |
| [Threat model](docs/threat-model.md) | What Writ defends against, and what it doesn't |
| [Security controls](docs/compliance.md) | How they relate to SOC 2 and ISO 27001 |
| [Decision records](docs/adr/) | Why it's built this way |

`make help` lists the development commands. [CONTRIBUTING.md](CONTRIBUTING.md)
says how to send a change, and how the tests are organized.

## Security

To report a vulnerability, follow [SECURITY.md](SECURITY.md); please don't open a
public issue.

## License

Writ is open source under [Apache-2.0](LICENSE): all of it, with no paid edition.
