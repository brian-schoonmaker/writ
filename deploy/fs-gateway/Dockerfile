# Writ in front of a third-party stdio MCP server: the official reference
# filesystem server (@modelcontextprotocol/server-filesystem, pinned in
# package-lock.json). Writ spawns it as a child process (generic stdio
# adapter); nothing Writ-specific is configured for it.
#
# Build context is the repository root (see docker-compose.yml).

FROM golang:1.27.5-alpine AS build
WORKDIR /src
ENV CGO_ENABLED=0 GOTOOLCHAIN=local
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go build -trimpath -ldflags="-s -w" -o /out/writ ./cmd/writ

FROM node:22.23.4-alpine
WORKDIR /opt/fsmcp
COPY deploy/fs-gateway/package.json deploy/fs-gateway/package-lock.json ./
# Exact versions from the lockfile; no install scripts run.
RUN npm ci --ignore-scripts --omit=dev --no-audit --no-fund && npm cache clean --force
COPY --from=build /out/writ /usr/local/bin/writ
# The only directory the filesystem server may touch, seeded with examples.
COPY --chown=node:node deploy/fs-gateway/sandbox /sandbox
RUN mkdir -p /data && chown node:node /data
USER node
