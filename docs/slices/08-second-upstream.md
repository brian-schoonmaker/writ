# Slice 8: A second real upstream, config only

**Status:** done · **Cost:** offline · **Script:** [`scripts/validate/slice-08.sh`](../../scripts/validate/slice-08.sh)

## Goal

Prove the adapter seam: put a server Writ didn't write behind it, with no
Writ code changes, and show every control from slices 3–7 applies unchanged.
The server is the official reference filesystem MCP server
(`@modelcontextprotocol/server-filesystem` 2.3.0), a Node.js **stdio**
server, so this also exercises the generic stdio adapter where Render
exercises HTTP.

## What shipped

| Piece | Where | Why it matters |
|---|---|---|
| Files gateway | `docker-compose.yml` (`gateway-files`) | `writ serve -upstream-cmd "node …/server-filesystem/dist/index.js /sandbox"` on **8793**, admin on `127.0.0.1:9793`. No preset, no profile. |
| Pinned image | `deploy/fs-gateway/` | `writ` built from source + the server installed from a lockfile (`npm ci --ignore-scripts`) on `node:22.23.4-alpine`, running as `node`. |
| Sandbox | `deploy/fs-gateway/sandbox/`, volume `writ_fs-sandbox` | The only directory the server may touch; seeded with examples. |
| Policy data | `policies/writ/data.json` | `"files": {"mode": "readwrite"}`, the only policy change. |
| Decision record | [ADR 0011](../adr/0011-third-party-upstreams.md) | How third-party servers are pinned, isolated, and wired. |

**Go code changed in this slice: none.**

How the server's own annotations classify its tools:

| Class | Tools |
|---|---|
| read (10) | `read_file`, `read_text_file`, `read_media_file`, `read_multiple_files`, `list_directory`, `list_directory_with_sizes`, `directory_tree`, `search_files`, `get_file_info`, `list_allowed_directories` |
| write (3) | `append_file`, `create_directory`, `copy_file` |
| destructive (3) | `write_file`, `edit_file`, `move_file` |

## Validate automatically

```sh
cd ~/repos/writ
make validate SLICE=8
```

Expected: `All 34 checks passed.` and a note about `make reset-data`. The
first run builds the files gateway image (a minute or two).

## Validate by hand

Run these from `~/repos/writ`. Each block is safe to paste as-is.

### 1. Start everything

```sh
make build && make start
docker compose logs gateway-files | grep -E 'running on stdio|synced tools'
```

Expected: six `waiting for ... ok` lines, including
`http://localhost:8793/healthz`, then `Secure MCP Filesystem Server running on stdio`
and `synced tools upstream=files count=16`.

### 2. The gateway is configuration, not code

```sh
docker compose config --format json | jq -r '.services["gateway-files"].command | join(" ")'
git diff main --stat -- '*.go'
```

Expected: a `writ serve ... -upstream-cmd=node ... /sandbox ...` command line
with no `-upstream-preset`, and (on this slice's branch) no Go files changed.

### 3. See the tools and their classes

```sh
./bin/mcpprobe -url http://localhost:8793/mcp tools
```

Expected: 16 tools; `read_text_file` read-only, `write_file` destructive,
`append_file` neither.

### 4. Read a file through Writ

```sh
./bin/mcpprobe -url http://localhost:8793/mcp call read_text_file '{"path":"/sandbox/notes/todo.md"}'
```

Expected: `"content": "- Ship v2 to staging\n- Ask a human before touching production\n"`
(plus any lines appended by earlier runs).

### 5. The server's own sandbox still holds (negative case)

```sh
./bin/mcpprobe -url http://localhost:8793/mcp call read_text_file '{"path":"/etc/passwd"}'
```

Expected: `Access denied - path outside allowed directories: /etc/passwd not in /sandbox`
and a non-zero exit. Writ forwarded the call (it's a read) and the server
refused it; both layers apply.

### 6. Token scopes work exactly as on Render

```sh
export WRIT_ADMIN_URL=http://localhost:9793
WRITE=$(./bin/writ token issue -agent notes-bot -for "$USER" -scope files:write -q)
./bin/mcpprobe -url http://localhost:8793/mcp -token "$WRITE" call append_file '{"path":"/sandbox/notes/todo.md","content":"- appended by notes-bot\n"}'
./bin/mcpprobe -url http://localhost:8793/mcp -token "$WRITE" call write_file '{"path":"/sandbox/notes/todo.md","content":"overwritten"}'
```

Expected: `Successfully appended to /sandbox/notes/todo.md`, then
`writ: denied by policy: agent "notes-bot"'s token doesn't allow destructive tools on "files" (it grants: files:write)`.

### 7. The audit log works the same way

```sh
./bin/writ audit tail -url "$WRIT_ADMIN_URL" -n 4
```

Expected: rows for upstream `files` with classes `read`/`write`/`destructive`,
`notes-bot for <you>` in `WHO`, a `tool_error` for `/etc/passwd`, and the
`denied` overwrite.

### 8. Read-only mode, without a restart

```sh
jq '.upstreams.files.mode = "readonly"' policies/writ/data.json > /tmp/writ-data.json && mv /tmp/writ-data.json policies/writ/data.json
sleep 3
./bin/mcpprobe -url http://localhost:8793/mcp -token "$WRITE" call append_file '{"path":"/sandbox/notes/todo.md","content":"x"}'
git checkout policies/writ/data.json
```

Expected: `writ: denied by policy: upstream "files" is read-only; append_file is a write tool`.

### 9. Stop

```sh
unset WRIT_ADMIN_URL
make stop
git status --short policies/
```

Expected: no changes under `policies/`. The sandbox keeps your edits;
`make reset-data` restores the seed files (and deletes audit logs and tokens).

## Troubleshooting

- **Port 8793 or 9793 busy:** `lsof -nP -iTCP:8793 -sTCP:LISTEN`.
- **`make start` is slow the first time:** it builds `writ-fs:dev` (Go build
  plus `npm ci`).
- **A token from another gateway gets 401 here:** expected. Issue with
  `-url http://localhost:9793` for this gateway.
