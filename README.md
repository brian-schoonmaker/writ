# Writ

**Scoped, short-lived, auditable access for AI agents.**

Writ is a gateway that sits between AI agents and the MCP servers and APIs they
operate. Agents get short-lived credentials that say what they may do, for
whom, and until when. Every tool call is checked against policy, risky calls
can require human approval, and everything is audited. Upstream secrets stay
in the gateway and never reach the agent.

Writ ships with a first-class adapter for the
[Render MCP server](https://render.com/docs/mcp-server), and works in front of
any MCP server through a generic adapter.

> Status: early development. See the [roadmap](docs/ROADMAP.md) for the
> slice-by-slice plan and what each slice lets you verify.

## Quick start

Requires Go 1.23+ (the right toolchain, 1.25+, downloads automatically).

```sh
make test     # unit tests with the race detector
make probe    # build, then list the fake upstream's tools
```

Expected `make probe` output:

```
TOOL         READ-ONLY  DESTRUCTIVE  DESCRIPTION
create_item  false      false        Create a new item.
delete_item  false      true         Permanently delete an item.
get_item     true       -            Get a single item by ID.
list_items   true       -            List all items.
reset_store  -          -            Reset the store to its seed data.
```

Call a tool:

```sh
./bin/mcpprobe -cmd ./bin/fakemcp call create_item '{"name":"gamma"}'
```

Over HTTP:

```sh
make fake-http                                            # terminal 1
./bin/mcpprobe -url http://localhost:8090/mcp call list_items   # terminal 2
```

With curl, see [docs/curl.md](docs/curl.md). MCP over HTTP needs an
`initialize` POST and a session header, so a bare `curl` GET is rejected.

## Layout

```
cmd/fakemcp           fake upstream MCP server (stdio or HTTP)
cmd/mcpprobe          minimal MCP client for manual verification
internal/fakeupstream fake server's tools: read, write, destructive, unannotated
docs/ROADMAP.md       slices and their validation checklists
docs/adr/             architecture decision records
```

`make help` lists all targets.

## License

Writ is open core. This repository is licensed under [Apache-2.0](LICENSE);
commercial features are licensed separately. See
[ADR 0004](docs/adr/0004-open-core-licensing.md) and
[CONTRIBUTING.md](CONTRIBUTING.md).
