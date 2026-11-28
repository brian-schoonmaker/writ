# 1. Go and the official MCP Go SDK

Date: 2026-11-28 · Status: accepted

## Context

Writ is a network gateway that sits in the request path of every agent tool
call. It needs low latency, easy static deployment, and a mature MCP
implementation on both sides (server toward agents, client toward upstreams).
Render's own MCP server is written in Go, as is most Kubernetes tooling.

## Decision

Write Writ in Go and use `github.com/modelcontextprotocol/go-sdk` for both the
server and client halves of the proxy.

## Consequences

- Single static binary; trivial to run locally, in a container, or on Render.
- The SDK requires Go 1.25+. `go.mod` pins `go 1.25.0`; with `GOTOOLCHAIN=auto`
  older local toolchains download the right one automatically.
- Kubernetes controllers (slices 9–10) can use `controller-runtime` in the same
  module and share policy and identity packages.
