// Package fakeupstream is a small, deterministic MCP server used as the
// upstream in tests, CI, and offline demos.
//
// Its tools deliberately cover every class Writ must reason about:
//
//	list_items    read-only
//	get_item      read-only
//	create_item   write (additive)
//	delete_item   destructive
//	reset_store   unannotated (Writ must treat it as Unknown and fail closed)
package fakeupstream

import (
	"context"
	"fmt"
	"sort"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Name is the implementation name the server reports during initialization.
const Name = "writ-fake-upstream"

// Item is the only resource type the fake upstream manages.
type Item struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Store is an in-memory, concurrency-safe item store.
type Store struct {
	mu     sync.Mutex
	items  map[string]Item
	nextID int
}

// NewStore returns a store seeded with two items so read tools return
// something useful on first use.
func NewStore() *Store {
	s := &Store{items: map[string]Item{}}
	s.seed()
	return s
}

func (s *Store) seed() {
	s.items = map[string]Item{}
	s.nextID = 0
	s.add("alpha")
	s.add("beta")
}

func (s *Store) add(name string) Item {
	s.nextID++
	it := Item{ID: fmt.Sprintf("item-%d", s.nextID), Name: name}
	s.items[it.ID] = it
	return it
}

func (s *Store) list() []Item {
	out := make([]Item, 0, len(s.items))
	for _, it := range s.items {
		out = append(out, it)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Tool inputs and outputs. The SDK derives JSON schemas from these types.

// ListItemsInput is the (empty) input to list_items.
type ListItemsInput struct{}

// ListItemsOutput is the output of list_items.
type ListItemsOutput struct {
	Items []Item `json:"items"`
}

// GetItemInput is the input to get_item.
type GetItemInput struct {
	ID string `json:"id" jsonschema:"the item ID, e.g. item-1"`
}

// CreateItemInput is the input to create_item.
type CreateItemInput struct {
	Name string `json:"name" jsonschema:"a human-readable name for the item"`
}

// DeleteItemInput is the input to delete_item.
type DeleteItemInput struct {
	ID string `json:"id" jsonschema:"the item ID to delete"`
}

// DeleteItemOutput is the output of delete_item.
type DeleteItemOutput struct {
	Deleted string `json:"deleted"`
}

// ResetStoreInput is the (empty) input to reset_store.
type ResetStoreInput struct{}

// ResetStoreOutput is the output of reset_store.
type ResetStoreOutput struct {
	Count int `json:"count"`
}

func ptr[T any](v T) *T { return &v }

// NewServer returns an MCP server backed by store.
func NewServer(store *Store) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: Name, Version: "0.1.0"}, nil)

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "list_items",
		Description: "List all items.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(_ context.Context, _ *mcp.CallToolRequest, _ ListItemsInput) (*mcp.CallToolResult, ListItemsOutput, error) {
		store.mu.Lock()
		defer store.mu.Unlock()
		return nil, ListItemsOutput{Items: store.list()}, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "get_item",
		Description: "Get a single item by ID.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(_ context.Context, _ *mcp.CallToolRequest, in GetItemInput) (*mcp.CallToolResult, Item, error) {
		store.mu.Lock()
		defer store.mu.Unlock()
		it, ok := store.items[in.ID]
		if !ok {
			return nil, Item{}, fmt.Errorf("item %q not found", in.ID)
		}
		return nil, it, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "create_item",
		Description: "Create a new item.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(false)},
	}, func(_ context.Context, _ *mcp.CallToolRequest, in CreateItemInput) (*mcp.CallToolResult, Item, error) {
		if in.Name == "" {
			return nil, Item{}, fmt.Errorf("name is required")
		}
		store.mu.Lock()
		defer store.mu.Unlock()
		return nil, store.add(in.Name), nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "delete_item",
		Description: "Permanently delete an item.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(true), IdempotentHint: true},
	}, func(_ context.Context, _ *mcp.CallToolRequest, in DeleteItemInput) (*mcp.CallToolResult, DeleteItemOutput, error) {
		store.mu.Lock()
		defer store.mu.Unlock()
		if _, ok := store.items[in.ID]; !ok {
			return nil, DeleteItemOutput{}, fmt.Errorf("item %q not found", in.ID)
		}
		delete(store.items, in.ID)
		return nil, DeleteItemOutput{Deleted: in.ID}, nil
	})

	// No annotations on purpose: per the MCP spec this defaults to
	// "may be destructive", and Writ must not assume otherwise.
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "reset_store",
		Description: "Reset the store to its seed data.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, _ ResetStoreInput) (*mcp.CallToolResult, ResetStoreOutput, error) {
		store.mu.Lock()
		defer store.mu.Unlock()
		store.seed()
		return nil, ResetStoreOutput{Count: len(store.items)}, nil
	})

	return srv
}
