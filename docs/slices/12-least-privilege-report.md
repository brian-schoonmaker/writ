# Slice 12: Least-privilege report

**Status:** done · **Cost:** offline

## Goal

Agents get more access than they need, and nobody checks. Writ already
knows every token's scopes and records every call, so it can show what each
agent was allowed to do against what it actually did, and suggest the
narrowest scopes and policy that would still have allowed every call.

## What shipped

| Piece | Where | Why it matters |
|---|---|---|
| Analysis | `internal/privilege` | Per agent: granted vs. used level, calls, tools, denials, verdict, and suggestions. Pure function, unit tested. |
| Admin endpoint | `GET /report/privileges?since=14d` | On the admin API (local only), for any gateway with an audit log and tokens. |
| CLI | `writ report [-since 14d] [-json]` | A table, then numbered suggestions with commands to run or patches to apply. |
| Audit paging | `audit.Each` | Reads the whole log oldest-first in pages. |
| Decision record | [ADR 0016](../adr/0016-least-privilege-report.md) | What counts as granted and used, and why suggestions only ever narrow. |

Verdicts: **over-privileged** (used less than granted), **unused** (no
successful calls), **needs-review** (denied calls its scopes didn't allow;
Writ never suggests more access), **right-sized**, **inactive** (no
current access).

## Automated tests

`internal/privilege`, and `TestTokensAndLeastPrivilegeReport` in `cmd/writ`: `make test`.

## Validate by hand

Run these from `~/repos/writ`. Each block is safe to paste as-is. These
steps use the regular Render gateway, so your report also includes agents
from earlier slices.

### 1. Start the servers

```sh
make build && make start
```

### 2. Give an agent too much, and use a little

```sh
TOKEN=$(./bin/writ token issue -agent greedy-bot -scope render:destructive -q)
./bin/mcpprobe -url http://localhost:8791/mcp -token "$TOKEN" call list_services > /dev/null
./bin/writ token issue -agent idle-bot -scope render:write -q > /dev/null
```

### 3. Read the report

```sh
./bin/writ report
```

Expected: a table with `greedy-bot   destructive  read  1  0  over-privileged`
and `idle-bot  write  none  0  0  unused`, then suggestions such as:

```
1. greedy-bot can use destructive tools on render but used only read tools in 14 days (1 call). Narrow it to render:read.
   $ writ token issue -agent greedy-bot -scope render:read   # then revoke: tok_…
```

If the agent's tokens act for someone (`-for alice`), the suggested command
says so too: the two-person rule depends on it.

### 4. Follow the suggestion

Run the suggested `writ token issue …` line, then revoke the old token(s)
it names after `# then revoke:`:

```sh
OLD=$(./bin/writ report -json | jq -r '.agents[] | select(.agent == "greedy-bot") | .suggestions[0].command' | sed 's/.*revoke: //')
./bin/writ token issue -agent greedy-bot -scope render:read -q > /dev/null
./bin/writ token revoke $OLD
./bin/writ report -json | jq -r '.agents[] | select(.agent == "greedy-bot") | .verdict'
```

Expected: `right-sized` (it now holds `render:read`, which covers
everything it did).

### 5. The same over HTTP

```sh
curl -s -H "Authorization: Bearer $(cat .writ/admin-token)" 'http://localhost:9791/report/privileges?since=1d' | jq '.agents[] | {agent, granted, used, verdict}'
curl -s -H "Authorization: Bearer $(cat .writ/admin-token)" -o /dev/null -w '%{http_code}\n' 'http://localhost:9791/report/privileges?since=400d'
```

Expected: the agents as JSON, then `400` (windows are limited to a year).

### 6. Clean up

```sh
make stop
```

## Kubernetes

The report works the same through `make kind-forward`:
`./bin/writ report -url http://localhost:9794`. For workloads (agents named
`<serviceaccount>@<namespace>`), suggestions are `serviceAccountGrants`
patches for the `MCPUpstream`.
