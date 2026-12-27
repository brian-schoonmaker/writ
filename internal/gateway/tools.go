package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/audit"
	"github.com/brian-schoonmaker/writ/internal/policy"
	"github.com/brian-schoonmaker/writ/internal/toolpin"
)

// ToolStatus says whether agents can use a tool.
type ToolStatus string

const (
	// ToolAccepted is a tool whose definition is the accepted one. The rest
	// are held: agents don't see them, and calls are refused.
	ToolAccepted ToolStatus = "accepted"
	// ToolNew is one the upstream added after the first start.
	ToolNew ToolStatus = "new"
	// ToolChanged is one whose definition differs from the accepted one.
	ToolChanged ToolStatus = "changed"
	// ToolUnusable is one whose definition MCP doesn't allow.
	ToolUnusable ToolStatus = "unusable"
)

// ToolInfo describes a tool the upstream offers.
type ToolInfo struct {
	Name   string       `json:"name"`
	Status ToolStatus   `json:"status"`
	Class  policy.Class `json:"class"`
	// AcceptedClass is what the tool counted as before it changed.
	AcceptedClass policy.Class `json:"acceptedClass,omitempty"`
	// Problem says what is wrong with an unusable definition.
	Problem string `json:"problem,omitempty"`
	// Digest identifies Definition. Accepting a tool names the digest, so
	// it can't accept something that nobody looked at.
	Digest     string          `json:"digest"`
	Definition json.RawMessage `json:"definition"`
	// Accepted is the accepted definition, if Definition isn't.
	Accepted json.RawMessage `json:"accepted,omitempty"`
}

func (t ToolInfo) held() bool { return t.Status != ToolAccepted }

// why tells an agent why it can't use a held tool.
func (t ToolInfo) why() string {
	switch t.Status {
	case ToolNew:
		return "the server added this tool, and an operator has not accepted it yet"
	case ToolChanged:
		return "the server changed this tool's definition, and an operator has not accepted the change yet"
	default:
		return "the server's definition of this tool is not valid"
	}
}

// heldError stops a call to a held tool on its way out.
type heldError struct{ why string }

func (e heldError) Error() string { return e.why }

// Reasons AcceptTool refuses.
var (
	ErrNoSuchTool  = errors.New("the upstream has no such tool")
	ErrNotHeld     = errors.New("the tool is already accepted")
	ErrUnusable    = errors.New("the definition is not valid, so the tool can't be used")
	ErrToolChanged = errors.New("the tool's definition is not the one you reviewed; look again")
)

// PinTools keeps accepted tool definitions in s. Without it they last as long
// as the gateway does. Call it before Sync.
func (g *Gateway) PinTools(s *toolpin.Store) { g.pins = s }

// Tools lists what the upstream offers, by name.
func (g *Gateway) Tools() []ToolInfo {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]ToolInfo, 0, len(g.tools))
	for _, name := range slices.Sorted(maps.Keys(g.tools)) {
		out = append(out, g.tools[name])
	}
	return out
}

// AcceptTool lets agents use a held tool, if its definition is still the one
// digest names.
func (g *Gateway) AcceptTool(name, digest, by string) (ToolInfo, error) {
	g.syncMu.Lock()
	defer g.syncMu.Unlock()
	t, ok := g.tool(name)
	switch {
	case !ok:
		return t, ErrNoSuchTool
	case t.Status == ToolUnusable:
		return t, ErrUnusable
	case !t.held():
		return t, ErrNotHeld
	case t.Digest != digest:
		return t, ErrToolChanged
	}
	if err := g.pins.Accept(toolpin.Accepted{name: {Definition: t.Definition, AcceptedAt: time.Now().UTC(), AcceptedBy: by}}); err != nil {
		return t, err
	}
	g.log.Info("tool accepted", "tool", name, "class", t.Class, "by", by, "digest", digest)
	if err := g.applyTools(); err != nil {
		return t, err
	}
	t, _ = g.tool(name)
	return t, nil
}

func (g *Gateway) tool(name string) (ToolInfo, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	t, ok := g.tools[name]
	return t, ok
}

// WatchTools looks for changes to the upstream's tools until ctx ends.
func (g *Gateway) WatchTools(ctx context.Context, every time.Duration) {
	if every <= 0 {
		return
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	failing := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := g.Sync(sctx)
		cancel()
		if err != nil && ctx.Err() == nil && !failing {
			g.log.Warn("could not check the upstream's tools for changes", "error", err)
		}
		failing = err != nil
	}
}

// syncTools reads the upstream's tools and makes the gateway's match.
func (g *Gateway) syncTools(ctx context.Context, cs *mcp.ClientSession) error {
	g.syncMu.Lock()
	defer g.syncMu.Unlock()
	offered := map[string]*mcp.Tool{}
	for t, err := range cs.Tools(ctx, nil) {
		if err != nil {
			return fmt.Errorf("list upstream tools: %w", err)
		}
		offered[t.Name] = t
	}
	if err := g.pins.Reload(); err != nil {
		g.log.Error("keeping the tools accepted before", "error", err)
	}
	g.offered = offered
	return g.applyTools()
}

// applyTools compares the upstream's tools with the accepted ones and
// registers the result. The first list a gateway ever sees is accepted as it
// is. The caller holds syncMu.
func (g *Gateway) applyTools() error {
	defs := make(map[string]json.RawMessage, len(g.offered))
	for name, t := range g.offered {
		b, err := json.Marshal(t)
		if err != nil {
			return fmt.Errorf("tool %q: %w", name, err)
		}
		defs[name] = b
	}
	if g.pins.Empty() {
		first := toolpin.Accepted{}
		for name, def := range defs {
			first[name] = toolpin.Entry{Definition: def, AcceptedAt: time.Now().UTC()}
		}
		if err := g.pins.Accept(first); err != nil {
			return pinError{err}
		}
		g.log.Info("accepted the upstream's tools as they are; later changes wait for an operator", "count", len(first))
	}

	profile := policy.Overrides{Base: g.profile, Tools: g.classes}
	next := make(map[string]ToolInfo, len(g.offered))
	for name, t := range g.offered {
		info, err := g.inspect(t, defs[name], profile)
		if err != nil {
			return fmt.Errorf("tool %q: %w", name, err)
		}
		next[name] = info
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	first := g.tools == nil
	changed := 0
	for name, t := range next {
		was, ok := g.tools[name]
		// Registering a tool tells every agent that the list changed.
		if ok && was.Status == t.Status && was.Digest == t.Digest && was.Class == t.Class {
			continue
		}
		changed++
		if t.held() {
			g.log.Warn("tool held until an operator accepts it (writ tools accept)", "tool", name, "status", t.Status, "class", t.Class, "accepted_class", t.AcceptedClass, "problem", t.Problem)
			g.server.AddTool(&mcp.Tool{Name: name, InputSchema: json.RawMessage(`{"type":"object"}`)}, g.refuse(t))
			continue
		}
		g.server.AddTool(g.offered[name], g.handler(t))
	}
	var removed []string
	for name := range g.tools {
		if _, ok := next[name]; !ok {
			removed = append(removed, name)
		}
	}
	if len(removed) > 0 {
		g.server.RemoveTools(removed...)
	}
	g.tools = next
	if first {
		// Probably a typo, and then the tool it was meant for keeps its old class.
		for _, name := range slices.Sorted(maps.Keys(g.classes)) {
			if _, ok := next[name]; !ok {
				g.log.Warn("a tool class is set for a tool the upstream doesn't have", "tool", name)
			}
		}
	}
	if first || changed > 0 || len(removed) > 0 {
		g.log.Info("synced tools", "count", len(next), "changed", changed, "removed", len(removed))
	}
	return nil
}

// inspect compares a tool with its accepted definition.
func (g *Gateway) inspect(t *mcp.Tool, def json.RawMessage, profile policy.Profile) (ToolInfo, error) {
	digest, err := toolpin.Digest(def)
	if err != nil {
		return ToolInfo{}, err
	}
	info := ToolInfo{Name: t.Name, Status: ToolAccepted, Class: profile.Classify(t), Digest: digest, Definition: def}
	if err := usable(t); err != nil {
		info.Status, info.Problem = ToolUnusable, err.Error()
		return info, nil
	}
	was, ok := g.pins.Get(t.Name)
	if !ok {
		info.Status = ToolNew
		return info, nil
	}
	accepted, err := toolpin.Digest(was.Definition)
	if err != nil {
		return ToolInfo{}, err
	}
	if accepted != digest {
		info.Status, info.Accepted = ToolChanged, was.Definition
		var old mcp.Tool
		if err := json.Unmarshal(was.Definition, &old); err == nil {
			info.AcceptedClass = profile.Classify(&old)
		}
	}
	return info, nil
}

// usable tries a definition on a server of its own: AddTool panics on what it
// doesn't allow, and an upstream mustn't be able to stop the gateway.
func usable(t *mcp.Tool) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%v", r)
		}
	}()
	mcp.NewServer(&mcp.Implementation{Name: "writ"}, nil).AddTool(t, nil)
	return nil
}

// refuse answers calls to a held tool, so the agent learns why and the audit
// log has the attempt.
func (g *Gateway) refuse(t ToolInfo) mcp.ToolHandler {
	return func(ctx context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		audit.SetClass(ctx, string(t.Class))
		return g.deny(ctx, t.Name, t.why()), nil
	}
}

// hideHeld leaves held tools out of what agents see: a changed description is
// the first thing an agent would read.
func (g *Gateway) hideHeld(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		res, err := next(ctx, method, req)
		if list, ok := res.(*mcp.ListToolsResult); ok && err == nil && list != nil {
			shown := *list
			shown.Tools = slices.DeleteFunc(slices.Clone(list.Tools), func(t *mcp.Tool) bool {
				info, ok := g.tool(t.Name)
				return !ok || info.held()
			})
			return &shown, nil
		}
		return res, err
	}
}

// pinError means accepted tools can't be saved, which retrying won't fix.
type pinError struct{ error }

func (e pinError) Unwrap() error { return e.error }
