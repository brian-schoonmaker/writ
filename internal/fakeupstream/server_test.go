package fakeupstream_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/fakeupstream"
)

func connect(t *testing.T) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	serverT, clientT := mcp.NewInMemoryTransports()

	srv := fakeupstream.NewServer(fakeupstream.NewStore())
	ss, err := srv.Connect(ctx, serverT, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	t.Cleanup(func() { _ = ss.Close() })

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, nil)
	cs, err := client.Connect(ctx, clientT, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func TestToolAnnotations(t *testing.T) {
	cs := connect(t)
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}

	got := map[string]*mcp.ToolAnnotations{}
	for _, tool := range res.Tools {
		got[tool.Name] = tool.Annotations
	}

	tests := []struct {
		tool            string
		wantAnnotations bool
		readOnly        bool
		destructive     *bool
	}{
		{tool: "list_items", wantAnnotations: true, readOnly: true},
		{tool: "get_item", wantAnnotations: true, readOnly: true},
		{tool: "create_item", wantAnnotations: true, destructive: ptr(false)},
		{tool: "delete_item", wantAnnotations: true, destructive: ptr(true)},
		{tool: "reset_store", wantAnnotations: false},
	}
	if len(got) != len(tests) {
		t.Errorf("got %d tools, want %d", len(got), len(tests))
	}
	for _, tc := range tests {
		t.Run(tc.tool, func(t *testing.T) {
			ann, ok := got[tc.tool]
			if !ok {
				t.Fatalf("tool %q not listed", tc.tool)
			}
			if !tc.wantAnnotations {
				if ann != nil {
					t.Fatalf("want no annotations, got %+v", ann)
				}
				return
			}
			if ann == nil {
				t.Fatal("want annotations, got nil")
			}
			if ann.ReadOnlyHint != tc.readOnly {
				t.Errorf("ReadOnlyHint = %v, want %v", ann.ReadOnlyHint, tc.readOnly)
			}
			if !equalPtr(ann.DestructiveHint, tc.destructive) {
				t.Errorf("DestructiveHint = %v, want %v", deref(ann.DestructiveHint), deref(tc.destructive))
			}
		})
	}
}

func TestItemLifecycle(t *testing.T) {
	cs := connect(t)

	var created fakeupstream.Item
	call(t, cs, "create_item", map[string]any{"name": "gamma"}, &created)
	if created.Name != "gamma" || created.ID == "" {
		t.Fatalf("unexpected created item: %+v", created)
	}

	var fetched fakeupstream.Item
	call(t, cs, "get_item", map[string]any{"id": created.ID}, &fetched)
	if fetched != created {
		t.Fatalf("get_item = %+v, want %+v", fetched, created)
	}

	var deleted fakeupstream.DeleteItemOutput
	call(t, cs, "delete_item", map[string]any{"id": created.ID}, &deleted)
	if deleted.Deleted != created.ID {
		t.Fatalf("deleted = %q, want %q", deleted.Deleted, created.ID)
	}

	res := rawCall(t, cs, "get_item", map[string]any{"id": created.ID})
	if !res.IsError {
		t.Fatal("get_item after delete: want tool error, got success")
	}
}

func TestResetStore(t *testing.T) {
	cs := connect(t)
	call(t, cs, "create_item", map[string]any{"name": "gamma"}, nil)

	var reset fakeupstream.ResetStoreOutput
	call(t, cs, "reset_store", map[string]any{}, &reset)

	var list fakeupstream.ListItemsOutput
	call(t, cs, "list_items", map[string]any{}, &list)
	if reset.Count != 2 || len(list.Items) != 2 {
		t.Fatalf("after reset: count=%d items=%d, want 2 and 2", reset.Count, len(list.Items))
	}
}

func rawCall(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: protocol error: %v", name, err)
	}
	return res
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any, out any) {
	t.Helper()
	res := rawCall(t, cs, name, args)
	if res.IsError {
		t.Fatalf("%s: tool error: %v", name, res.Content)
	}
	if out == nil {
		return
	}
	b, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatalf("%s: marshal structured content: %v", name, err)
	}
	if err := json.Unmarshal(b, out); err != nil {
		t.Fatalf("%s: decode structured content: %v", name, err)
	}
}

func ptr[T any](v T) *T { return &v }

func equalPtr(a, b *bool) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func deref(b *bool) any {
	if b == nil {
		return "<nil>"
	}
	return *b
}
