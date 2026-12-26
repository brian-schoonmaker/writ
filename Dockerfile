# One image with every Writ binary. docker-compose.yml picks which one each
# service runs, so new servers in later slices are just new services. The
# fs-gateway target is a second image: Writ next to a third-party MCP server.

# The scenario lab's web console (web/lab), embedded in the writ binary.
FROM node:22.23.4-alpine AS web
WORKDIR /src/web/lab
COPY web/lab/package.json web/lab/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/lab/ ./
# The stylesheet it shares with the pages Go serves.
COPY internal/webui/base.css /src/internal/webui/
RUN npm run build

FROM golang:1.27.5-alpine AS modules
WORKDIR /src
ENV CGO_ENABLED=0 GOTOOLCHAIN=local
COPY go.mod go.sum ./
RUN go mod download

# The packages Writ imports from other modules. Most changes to Writ leave
# this list as it was, and then the build below reuses their compiled layer.
FROM modules AS imports
COPY . .
RUN go list -deps -f '{{with .Module}}{{if not .Main}}{{$.ImportPath}}{{end}}{{end}}' ./cmd/... | sort > /imports.txt

FROM modules AS build
COPY --from=imports /imports.txt /
# Compiling these (Kubernetes, OPA, SQLite) is most of the work. The flags
# have to match the build of Writ, or it compiles them again.
RUN go build -trimpath $(cat /imports.txt)

COPY . .
COPY --from=web /src/internal/labui/dist/ ./internal/labui/dist/
RUN go build -trimpath -ldflags="-s -w" -o /out/ ./cmd/... && mkdir -p /data
# The policy in ./policies, built into a bundle, for deployments without a
# bundle server (the Render Blueprint): -policy-config=/opt/writ/policy/opa.yaml
# simulators.yaml is the same policy, open to calls without a token.
RUN mkdir -p /policy && /out/writ policy build -dir policies -out /policy/bundle.tar.gz && \
    cp deploy/opa/bundled.yaml /policy/opa.yaml && \
    /out/writ policy build -dir policies -settings deploy/opa/simulators.json -out /policy/simulators.tar.gz && \
    cp deploy/opa/bundled-simulators.yaml /policy/simulators.yaml && chmod 0644 /policy/*

# Writ in front of a third-party stdio MCP server: the official reference
# filesystem server (@modelcontextprotocol/server-filesystem, pinned in
# package-lock.json). Writ spawns it as a child process (generic stdio
# adapter); nothing Writ-specific is configured for it.
FROM node:22.23.4-alpine AS fs-gateway
WORKDIR /opt/fsmcp
COPY deploy/fs-gateway/package.json deploy/fs-gateway/package-lock.json ./
# Exact versions from the lockfile; no install scripts run.
RUN npm ci --ignore-scripts --omit=dev --no-audit --no-fund && npm cache clean --force
COPY --from=build /out/writ /usr/local/bin/writ
# The only directory the filesystem server may touch, seeded with examples.
COPY --chown=node:node deploy/fs-gateway/sandbox /sandbox
RUN mkdir -p /data && chown node:node /data
USER node

# Last, so it is what a build without a target makes.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/ /usr/local/bin/
COPY --from=build /policy/ /opt/writ/policy/
# The scenario lab's example workspace (writ lab -dir /opt/writ/scenarios).
COPY --from=build --chown=65532:65532 /src/scenarios/ /opt/writ/scenarios/
# Writable state (the audit log). Owned by the distroless nonroot user, so a
# named volume mounted here inherits that ownership.
COPY --from=build --chown=65532:65532 /data /data
# Numeric so Kubernetes can verify runAsNonRoot (65532 is distroless "nonroot").
USER 65532:65532
