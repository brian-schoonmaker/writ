# One image with every Writ binary. docker-compose.yml picks which one each
# service runs, so new servers in later slices are just new services.

# The scenario lab's web console (web/lab), embedded in the writ binary.
FROM node:22.23.4-alpine AS web
WORKDIR /src/web/lab
COPY web/lab/package.json web/lab/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/lab/ ./
RUN npm run build

FROM golang:1.27.5-alpine AS build
WORKDIR /src
ENV CGO_ENABLED=0 GOTOOLCHAIN=local

COPY go.mod go.sum ./
RUN go mod download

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
