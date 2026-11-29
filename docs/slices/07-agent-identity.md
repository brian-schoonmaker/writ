# Slice 7: Agent identity

**Status:** done · **Cost:** offline · **Script:** [`scripts/validate/slice-07.sh`](../../scripts/validate/slice-07.sh)

## Goal

Know who is calling. Agents present short-lived tokens that say which agent
they are, which person they act for, what task they're on, and what they may
do. Policy enforces the grant; the audit log and approvals show the identity
instead of a self-reported client name.

## What shipped

| Piece | Where | Why it matters |
|---|---|---|
| Token issuer | `internal/identity` | Ed25519 JWTs, RFC 8693 delegation (`sub` = person, `act.sub` = agent), 15m default / 24h max, per-gateway key and audience, persistent revocation. |
| Verification | `identity.Middleware` | Bad, expired, tampered, revoked, or foreign tokens → 401 with a `WWW-Authenticate` challenge; sessions bound to identity (403 on reuse). |
| Admin API | `POST /tokens`, `GET /tokens`, `POST /tokens/{id}/revoke`, `GET /.well-known/jwks.json` | On the localhost admin listener; issuing and revoking need the `X-Writ-Admin` header. |
| CLI | `writ token issue / list / revoke` | `-agent`, `-for`, `-task`, `-scope render:read`, `-ttl`. |
| Policy | `policies/writ/authz.rego` | Hierarchical scopes (`read` < `write` < `destructive`, `:*`, `*`); `allow_anonymous`. 13 new Rego tests (37 total). |
| Audit and approvals | `internal/audit`, `internal/approval` | `agent`, `on_behalf_of`, `token_id`; the `WHO` column shows `deploy-bot for alice`. |
| Docker | `docker-compose.yml` | Both gateways issue tokens (`-identity-dir=/data`); keys persist with the audit volume. |
| Decision record | [ADR 0010](../adr/0010-agent-identity.md) | Token design and why anonymous access is a policy setting. |

Scopes, from least to most:

| Scope | Allows on `render` |
|---|---|
| `render:read` | `list_services`, `get_service`, `list_deploys`, … |
| `render:write` | the above + `create_web_service`, `update_cron_job`, … |
| `render:destructive` or `render:*` | the above + `trigger_deploy`, `update_environment_variables`, … |
| `*` | everything on every upstream of this gateway |

Scopes never bypass other rules: a `*` token still can't deploy to a
protected environment.

## Validate automatically

```sh
cd ~/repos/writ
make validate SLICE=7
```

Expected: `All 41 checks passed.` The script briefly turns off anonymous
access in `policies/writ/data.json` and restores it; it refuses to run if
`policies/` has uncommitted changes.

## Validate by hand

Run these from `~/repos/writ`. Each block is safe to paste as-is.

### 1. Start the servers and set up shell variables

```sh
make build && make start
export WRIT_ADMIN_URL=http://localhost:9791
RG=http://localhost:8791/mcp
H=(-H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream')
INIT='{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"curl","version":"0"}}}'
```

Expected: five `waiting for ... ok` lines.

### 2. Issue a read-only token for an agent acting for you

```sh
TOKEN=$(./bin/writ token issue -agent deploy-bot -for "$USER" -task "check services" -scope render:read -q)
echo "$TOKEN" | cut -d. -f2 | tr '_-' '/+' | base64 -d 2>/dev/null; echo
```

Expected: claims with `"sub":"<you>"`, `"act":{"sub":"deploy-bot"}`,
`"aud":["writ:render"]`, `"scope":"render:read"`, and `exp` 900 seconds after
`iat`.

### 3. Open a session with the token

```sh
SID=$(curl -s -D - -o /dev/null "$RG" "${H[@]}" -H "Authorization: Bearer $TOKEN" -d "$INIT" | awk 'tolower($1)=="mcp-session-id:" {print $2}' | tr -d '\r'); echo "SID=$SID"
curl -s -o /dev/null -w '%{http_code}\n' "$RG" "${H[@]}" -H "Authorization: Bearer $TOKEN" -H "Mcp-Session-Id: $SID" -d '{"jsonrpc":"2.0","method":"notifications/initialized"}'
```

Expected: `SID=<random id>`, then `202`.

### 4. Reads work; deploys are outside the token's scope (negative case)

```sh
curl -s "$RG" "${H[@]}" -H "Authorization: Bearer $TOKEN" -H "Mcp-Session-Id: $SID" -d '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_services","arguments":{}}}' | jq -r '.result.content[0].text | fromjson | length'
curl -s "$RG" "${H[@]}" -H "Authorization: Bearer $TOKEN" -H "Mcp-Session-Id: $SID" -d '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"trigger_deploy","arguments":{"serviceId":"srv-sim-staging-api"}}}' | jq -r '.result.content[0].text'
```

Expected: `3`, then `writ: denied by policy: agent "deploy-bot"'s token doesn't allow destructive tools on "render" (it grants: render:read)`.

### 5. Bad and foreign tokens are rejected (negative case)

```sh
curl -s -D - -o /dev/null "$RG" "${H[@]}" -H "Authorization: Bearer garbage" -d "$INIT" | grep -iE '^HTTP|^www-authenticate'
FOREIGN=$(./bin/writ token issue -url http://localhost:9790 -agent deploy-bot -scope '*' -q)
curl -s -o /dev/null -w '%{http_code}\n' "$RG" "${H[@]}" -H "Authorization: Bearer $FOREIGN" -d "$INIT"
```

Expected: `HTTP/1.1 401 Unauthorized` with `Www-Authenticate: Bearer realm="writ:render", error="invalid_token"`,
then `401`: a token from the generic gateway, even with scope `*`, doesn't
work on the Render gateway.

### 6. Someone else can't use your session (negative case)

```sh
OTHER=$(./bin/writ token issue -agent other-bot -scope render:read -q)
curl -s -w ' [%{http_code}]\n' "$RG" "${H[@]}" -H "Authorization: Bearer $OTHER" -H "Mcp-Session-Id: $SID" -d '{"jsonrpc":"2.0","id":4,"method":"tools/list"}'
```

Expected: `session user mismatch`, then `[403]`.

### 7. The audit log shows who did what, for whom

```sh
./bin/writ audit tail -url "$WRIT_ADMIN_URL" -n 3
```

Expected: the `WHO` column reads `deploy-bot for <you>` for your calls, and
the deploy shows `denied` with the scope reason.

### 8. List and revoke tokens

```sh
./bin/writ token list
./bin/writ token revoke "$(echo "$TOKEN" | cut -d. -f2 | tr '_-' '/+' | base64 -d 2>/dev/null | jq -r .jti)"
curl -s -o /dev/null -w '%{http_code}\n' "$RG" "${H[@]}" -H "Authorization: Bearer $TOKEN" -d "$INIT"
```

Expected: a table of active tokens, `revoked tok_… (agent deploy-bot)`, then
`401`.

### 9. Require identity: turn off anonymous access (no restart)

```sh
ASID=$(curl -s -D - -o /dev/null "$RG" "${H[@]}" -d "$INIT" | awk 'tolower($1)=="mcp-session-id:" {print $2}' | tr -d '\r')
jq '.allow_anonymous = false' policies/writ/data.json > /tmp/writ-data.json && mv /tmp/writ-data.json policies/writ/data.json
sleep 3
curl -s "$RG" "${H[@]}" -H "Mcp-Session-Id: $ASID" -d '{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"list_services","arguments":{}}}' | jq -r '.result.content[0].text'
```

Expected: `writ: denied by policy: this gateway requires a Writ agent token; anonymous calls are not allowed`.

### 10. Restore and stop

```sh
git checkout policies/writ/data.json
unset WRIT_ADMIN_URL
make stop
git status --short policies/
```

Expected: no changes under `policies/`. Signing keys and issued tokens stay
in the Docker volumes; `make reset-data` deletes them.

## Troubleshooting

- **401 for a token you just issued:** check it came from the same gateway
  (`writ token issue -url` must match the gateway you call) and hasn't
  expired (`writ token list -all`).
- **403 "session user mismatch":** open a new session with the token you want
  to use; sessions are bound to the identity that created them.
- **Point Claude Code at the gateway with a token:**
  `claude mcp add --transport http writ-render http://localhost:8791/mcp --header "Authorization: Bearer $TOKEN"`.
  Tokens expire after 15 minutes by default; re-issue with a longer `-ttl`
  (max 24h) for a working session.
