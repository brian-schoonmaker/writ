# Slice 13: Short-lived upstream credentials

**Status:** done · **Cost:** offline

## Goal

The credential the gateway presents to the upstream should rotate. Old
credentials should die, and agents shouldn't notice.

Render's documentation describes creating API keys only in the Dashboard,
so Writ can't mint Render keys itself. This slice adds two general
mechanisms instead: short-lived credentials from a token service, and keys
from a file that something else rotates. It demonstrates both offline with
the Render simulator's token endpoint.

## What shipped

| Piece | Where | Why it matters |
|---|---|---|
| Short-lived credentials | `upstream.OAuthToken`, `-upstream-oauth-*` | Fetches expiring credentials (OAuth client credentials), replaces each with a third of its life left, rides out brief token-service outages. |
| Rotating file | `upstream.FileToken`, `-upstream-token-file` | Re-reads the file when it changes: Kubernetes Secret volumes, Vault Agent, external-secrets. The practical path for real Render keys. |
| Refresh and retry once | `internal/upstream` | A revoked or rotated credential is replaced and the request retried, so the agent never sees it. |
| Credential status | admin `GET /credentials` | Source, fingerprint, expiry, refresh count; never the credential. |
| Kubernetes | controller | The upstream Secret is mounted as a file, so rotating the Secret reaches running gateways without a restart. |
| Simulator token endpoint | `rendersim -sts-client-secret-env` | `/oauth/token` mints 15-second keys in the demo; `/oauth/revoke` simulates an incident. |
| Decision record | [ADR 0017](../adr/0017-short-lived-upstream-credentials.md) | The Render finding, the design, and its limits. |

```
agent ── one MCP session ──▶ gateway ──▶ Render simulator /mcp
                               │  Authorization: Bearer rnd_sts_A … B … C   (rotates every ~10s)
                               └──▶ /oauth/token (client credentials) ── 15-second keys
key A after 15s: 401 · revoke all: gateway gets D and retries · agent: every call ok
```

## Automated tests

`internal/upstream`, and `cmd/writ/credentials_test.go`: `make test`.

## Validate by hand

Run these from `~/repos/writ`. Each block is safe to paste as-is.

### 1. Start the servers and mint a key

```sh
make build && make start
curl -s -u writ-gateway:sts_dev_secret_not_a_secret -d grant_type=client_credentials http://localhost:8091/oauth/token | jq '{token_type, expires_in}'
```

Expected: `"token_type": "Bearer"`, `"expires_in": 15`.

### 2. A key dies on its own

```sh
KEY=$(curl -s -u writ-gateway:sts_dev_secret_not_a_secret -d grant_type=client_credentials http://localhost:8091/oauth/token | jq -r .access_token)
init() { curl -s -o /dev/null -w '%{http_code}\n' http://localhost:8091/mcp -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"me","version":"0"}}}'; }
init; sleep 16; init
```

Expected: `200`, then `401`.

### 3. Run a gateway with short-lived credentials

In a second terminal (leave it running):

```sh
cd ~/repos/writ && make build && ./bin/writ policy build -settings deploy/opa/simulators.json -out .writ/simulators-bundle.tar.gz
WRIT_POLICY_BUNDLE=$PWD/.writ/simulators-bundle.tar.gz WRIT_UPSTREAM_CLIENT_SECRET=sts_dev_secret_not_a_secret ./bin/writ serve -upstream-preset render -upstream-url http://localhost:8091/mcp -listen 127.0.0.1:8798 -admin-listen 127.0.0.1:9798 -admin-token-file .writ/admin-token -policy-config deploy/opa/local.yaml -upstream-oauth-token-url http://localhost:8091/oauth/token -upstream-oauth-client-id writ-gateway
```

Its log shows `upstream credential refreshed … source=oauth fingerprint=… expires_in=15s`
about every 10 seconds.

### 4. The agent doesn't notice

Back in the first terminal:

```sh
for i in $(seq 1 30); do ./bin/mcpprobe -url http://localhost:8798/mcp call list_services > /dev/null && printf 'ok ' || printf 'FAIL '; curl -s -H "Authorization: Bearer $(cat .writ/admin-token)" http://localhost:9798/credentials | jq -r .credential.fingerprint; sleep 1; done
```

Expected: 30 lines of `ok`, with the fingerprint changing every 10 seconds
or so.

### 5. Revoke every key, as you would after an incident

```sh
curl -s -u writ-gateway:sts_dev_secret_not_a_secret -X POST http://localhost:8091/oauth/revoke
./bin/mcpprobe -url http://localhost:8798/mcp call list_services | jq -r '.[0].text' | head -c 80; echo
curl -s -H "Authorization: Bearer $(cat .writ/admin-token)" http://localhost:9798/credentials | jq .credential
```

Expected: `{"revoked": N}`, then the services (the call still works: the
gateway got a new key and retried), then the credential's source,
fingerprint, expiry, and refresh count, with no key in sight.

### 6. Clean up

Press Ctrl-C in the gateway terminal, then:

```sh
make stop
```

## With real Render keys

Render issues API keys in its Dashboard. Point the gateway at a file and
rotate the file:

```sh
writ serve -upstream-preset render -upstream-token-file /run/secrets/render-api-key …
```

On Kubernetes, `credentialsSecretRef` on the `MCPUpstream` is mounted as
that file. To rotate: create a new key in the Dashboard, update the Secret,
wait for the gateway's log to say `upstream credential rotated`, then revoke
the old key in the Dashboard. No restart, and agents keep working.
