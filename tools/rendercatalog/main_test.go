package main

import (
	"os"
	"path/filepath"
	"testing"
)

const source = `package x

const toolName = "named_by_a_constant"

func offered() server.ServerTool {
	return server.ServerTool{Tool: mcp.NewTool("offered", mcp.WithDescription("a " + "b"), mcp.WithString("id", mcp.Required()))}
}

func constant() server.ServerTool {
	opts := []mcp.ToolOption{mcp.WithToolAnnotation(mcp.ToolAnnotation{DestructiveHint: pointers.From(false)}), mcp.WithString("summary")}
	opts = append(opts, more()...)
	return server.ServerTool{Tool: mcp.NewTool(toolName, opts...)}
}

func leftover() server.ServerTool { return server.ServerTool{Tool: mcp.NewTool("no_longer_offered")} }
`

const caller = `package x

func Tools() []server.ServerTool { return []server.ServerTool{offered(), constant()} }
`

func TestExtract(t *testing.T) {
	dir := t.TempDir()
	for name, code := range map[string]string{"tools.go": source, "server.go": caller} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(code), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := extract(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "named_by_a_constant" || got[1].Name != "offered" {
		t.Fatalf("tools: %+v", got)
	}
	c := got[0]
	if c.Annotations == nil || c.Annotations.DestructiveHint == nil || *c.Annotations.DestructiveHint {
		t.Errorf("annotations in the options slice: %+v", c.Annotations)
	}
	if c.ParamsResolved || c.InputSchema.Properties["summary"] == nil {
		t.Errorf("parameters in the options slice: %+v", c)
	}
	if o := got[1]; !o.ParamsResolved || o.Description != "a b" || len(o.InputSchema.Required) != 1 {
		t.Errorf("offered: %+v", o)
	}
}
