# One image with every Writ binary. docker-compose.yml picks which one each
# service runs, so new servers in later slices are just new services.

FROM golang:1.27.4-alpine AS build
WORKDIR /src
ENV CGO_ENABLED=0 GOTOOLCHAIN=local

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN go build -trimpath -ldflags="-s -w" -o /out/ ./cmd/... && mkdir -p /data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/ /usr/local/bin/
# Writable state (the audit log). Owned by the distroless nonroot user, so a
# named volume mounted here inherits that ownership.
COPY --from=build --chown=65532:65532 /data /data
# Numeric so Kubernetes can verify runAsNonRoot (65532 is distroless "nonroot").
USER 65532:65532
