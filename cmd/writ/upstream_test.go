package main

import (
	"testing"

	"github.com/brian-schoonmaker/writ/internal/upstream"
)

// The Render preset works with a Render MCP server the gateway starts itself.
func TestRenderPresetOverStdio(t *testing.T) {
	up, err := newUpstream(upstreamFlags{preset: "render", cmd: "render-mcp-server"})
	if err != nil || up.Name() != "render" {
		t.Fatalf("got %v, %v", up, err)
	}
	if _, err := newUpstream(upstreamFlags{preset: "render", cmd: "render-mcp-server", creds: upstream.EnvToken{Var: "KEY"}}); err == nil {
		t.Error("credentials a command can't be given were accepted")
	}
}
