# The scenario lab

The lab is where you try Writ: build a gateway setup (upstream, agents,
policy settings), write a scenario (what agents and approvers do, and what
should happen), and run it. Each run gets its own sandboxed gateway, and
you can see every call's path through Writ.

![The guided tour, running sso-approval: each call's path through Writ](images/lab-tour.png)

## Start it

In the folder of an unpacked [release](https://github.com/brian-schoonmaker/writ/releases/latest):

```sh
./writ lab       # http://localhost:8799
```

Or from the repository:

```sh
nvm install      # Node 22, to build the console
make lab
```

New to Writ? Open **Tour**: seven stops, each runs something real in about
five minutes.

## What's in it

| Page | What you do there |
|---|---|
| **Tour** | Learn Writ in seven stops: scoped tokens, policy, human approval, you as the approver, the audit log, and comparing policies. |
| **Try it** | Make [one call](#trying-one-call): pick a setup, an agent, and a tool, and see what Writ does with it. |
| **Scenarios** | Run the examples, or build your own: steps (call a tool, approve, deny, a person decides, revoke, verify or tamper with the audit log, wait) and what each should produce. Save it as a file, or run unsaved edits. |
| **Setups** | The gateways scenarios run against: upstream (a simulator, or a [real MCP server](#testing-your-own-mcp-servers)), agents and their scopes, approval timeouts, and every policy setting next to its default. |
| **Compare** | One scenario against up to eight setups. The table marks the steps that behave differently; steps a setup can't run (it lacks the agent) are shown but not counted. |
| **Runs** | Live and recent runs. Each call shows identity, target, policy, approval, upstream, and audit, with reasons, approvers, the audit seq, and a trace. **Cancel** stops a run; **Run again** repeats it. |

![Deciding a waiting call: the approver policy refuses alice (two-person rule)](images/lab-approve.png)

![Comparing scoped-tokens across the defaults and read-only mode](images/lab-compare.png)

## The other sites

The lab, the approvals site (with the team dashboard), and the dev inbox share
one look and link to each other, and all of them work on a phone, where people
often are when an approval arrives. `docker compose` sets the links up. Anywhere
else, name the sites to link to, once for each:

```sh
bin/writ lab -site-link Approvals=https://approvals.example.com -site-link Traces=https://traces.example.com
```

`writ approvals-site` and `writ-dev inbox` take `-site-link` too; for the
approvals site inside `writ serve` it's `-approvals-site-link`. The shared look
is `internal/webui`.

## Trying one call

**Try it** answers "what happens if this agent calls that tool?" without
writing a scenario. Setups link to it too.

- **Arguments.** Below them is what the tool takes, from its own schema: types,
  choices, defaults, and **Add** for the optional ones. Arguments the server
  would probably refuse are pointed out, but you can still send them. Scenario
  steps have the same hints.
- **Approval.** If policy holds the call, you decide it on the page, before the
  time shown runs out.
- **Save as a scenario** opens a new scenario that expects what just happened,
  so it can check that it stays that way. A decision you made becomes an
  approve or deny step, so it runs without you.

Each call gets a new gateway, so nothing carries over from the last one, except
what a real server keeps. The arguments stay out of the page's address. The lab
does keep them with the run, in memory.

## Testing your own MCP servers

A setup can stand in front of a real MCP server instead of a simulator, so you
can see how Writ would treat it before you deploy anything.

**One to start with.** `make lab` lists **memory**, the official MCP memory
server ([scenarios/servers.yaml](../scenarios/servers.yaml)). It runs on your
machine, needs no login, and labels its tools as read, write, or destructive.
The `memory` setup puts Writ in front of it: `reader` can only read, `writer`
can add notes, and `admin`'s deletes wait for bob. The first connection
downloads it from npm. Each run starts with no notes.

Make a scenario on that setup with these calls:

| Agent | Tool | Arguments | Result |
|---|---|---|---|
| `writer` | `create_entities` | `{"entities": [{"name": "Writ", "entityType": "project", "observations": ["a test"]}]}` | ok |
| `reader` | `read_graph` | `{}` | ok |
| `writer` | `delete_entities` | `{"entityNames": ["Writ"]}` | denied |
| `admin` | `delete_entities` | `{"entityNames": ["Writ"]}` | waits for bob |

**By URL.** In a setup, choose **A server by URL…** and enter its streamable
HTTP endpoint. If it needs a token, enter that too: the lab keeps it in memory
until it stops, sends it only to that URL, and never writes it to a file.

**By name.** Servers that run as a command, and credentials you don't want to
retype, go in a file you start the lab with:

```yaml
# servers.yaml
servers:
  - name: github
    url: https://api.githubcopilot.com/mcp/
    tokenEnv: GITHUB_TOKEN              # the variable's name, not the token
  - name: files
    description: A scratch directory
    command: [npx, -y, "@modelcontextprotocol/server-filesystem", /tmp/scratch]
    env: []                             # variables to pass on; it gets no others
  - name: render
    preset: render                      # Render's own URL, tool classes, and lookups
```

```sh
./bin/writ lab -servers servers.yaml     # or add yours to scenarios/servers.yaml
./bin/writ scenario run -servers servers.yaml scenarios/
```

Setups only name these servers. Someone who can edit a setup can't start a
program or see an address, argument, or credential.

Then:

1. **Test connection** connects as a run would and lists the tools by what Writ
   takes them to do. It calls none of them. Tools the server doesn't describe
   (no annotations) are *unknown*, and Writ always denies those.
2. **What tools do** lets you say it for those tools, or correct a label that's
   wrong: read, write, or destructive. It's saved in the setup:

   ```yaml
   upstream:
     kind: url
     url: https://mcp.deepwiki.com/mcp
     toolClasses:
       ask_wiki_question: read
   ```

   For a deployed gateway, use `writ serve -upstream-tool-class
   ask_wiki_question=read`, or `toolClasses` on the `MCPUpstream`.
3. **Real servers are read-only** until you turn on **Allow tools that change
   things**. After that, calls that policy allows really happen there. Pointing
   the setup at another server turns it off again.
4. **Ask a person before** (under Policy) makes chosen kinds of call wait for an
   approver, on any server. List the **Approvers** too.

Read-only relies on the server describing its tools honestly: one that calls a
destructive tool read-only is believed, unless you correct it. For a server you
don't trust, also use a read-only credential.

## Editing

- **Form or YAML.** Switch between them at the top of a setup or scenario. YAML
  is the file itself, saved exactly as you type it; it's also a way to paste one
  in. Both views edit the same draft.
- **Saving keeps your file's style.** A change made in the form leaves comments,
  key order, and quoting alone everywhere else. Blank lines are the exception:
  they go when the file changes.
- **Duplicate and Rename.** Renaming a setup also updates the scenarios that use
  it. The file moves too if it was named after the setup or scenario.
- **Fix broken files here.** A file that doesn't load is listed with the reason,
  and **Open** edits its text.
- **Mistakes show as you type.** Scopes, token lifetimes, policy values,
  arguments that aren't valid JSON, and agents the setup doesn't have all
  block Save and Run, with the reason. Scopes for another upstream are a
  warning: they're allowed but do nothing. The same checks apply to files, so
  a file with a mistake is listed as not loading.
- **New never replaces.** A new setup or scenario can't take a name that's in
  use, or overwrite a file that doesn't load.
- **Drafts aren't lost.** Leaving with unsaved changes asks first. A run of
  unsaved edits keeps them: **Edit scenario** (or Back) reopens the draft. Runs
  are in memory, so restarting the lab drops them.

## How it fits together

```
 browser ── console (React, embedded) ──▶ /api/v1 (OpenAPI) ──▶ scenario engine
                                              │                     │ one sandbox per run:
 scripts, CI ─────────────────────────────────┘                     │   gateway (as writ serve) + embedded OPA
 writ scenario run scenarios/ ─────────────────────────────────────▶│   + signed audit log + approvals
                                                                    │   + in-process upstream
 scenarios/*.yaml, scenarios/setups/*.yaml  ◀── the files are the source of truth
```

- **Files.** Setups and scenarios are versioned YAML
  ([format](../scenarios/README.md)). Anything made in the console is a file
  you can review, commit, and run in CI. `go test` runs every scenario in
  `scenarios/`.
- **Sandboxes.** Each run starts a real gateway, assembled the same way as
  `writ serve`, in a temporary directory, on loopback ports. Runs don't touch
  your servers or the repository's policy, and they can run side by side.
- **API first.** The console uses only `/api/v1`
  ([OpenAPI](../internal/labapi/openapi.yaml)), and so can anything else.

## Running it for a team

On your machine the lab serves loopback only and asks nobody: whoever can
reach `127.0.0.1` may do anything. To share it, turn on sign-in:

```sh
WRIT_LAB_OIDC_CLIENT_SECRET=… writ lab \
  -listen :8799 -public-url https://lab.example.com \
  -oidc-issuer https://accounts.example.com -oidc-client-id writ-lab \
  -dir /data/scenarios
```

- **Sign-in.** People sign in with your identity provider (OIDC with PKCE).
  Register `https://lab.example.com/auth/callback` as the redirect URI.
  Without `-oidc-issuer`, the lab refuses to listen beyond loopback.
- **Who may do what is policy.** The rule is `data.writ.lab.decision` in
  `policies/writ/lab.rego`, and the lists are in `data.writ.lab_access`:
  `viewers` may look; `operators` may also edit, run, and decide. Both take
  emails or `@domains`. By default the policy is the one built into the
  binary; `-policy-config` points the lab at your bundle server, like the
  gateway.
- **Real servers.** Operators can use the ones in `-servers`. Using any server
  by URL is off, because it lets an editor make the lab connect to whatever it
  can reach, such as your internal network; `-allow-urls` turns it on.
- **Decisions are yours.** Signed in, you approve or deny waiting calls as
  yourself, and the approver policy sees who you are.
- **Sessions.** Signed cookies (`HttpOnly`, `SameSite=Lax`, and `Secure` on
  https). They last 8 hours, or until restart unless `-session-key-env`
  supplies a key.
- **Requests.** Requests must name the lab's host. Writes must be JSON from
  the lab's own origin, and the console has a strict CSP.

Try team mode locally: `make start` runs it at <http://localhost:8804>,
signing in through the dev IdP. alice and bob are operators, carol is a
viewer, and mallory isn't listed.

What it doesn't do yet: it keeps runs in memory (the last 100), it doesn't
audit what people do in the lab itself, and it serves one workspace
directory. See the [threat model](threat-model.md#scenario-lab).
