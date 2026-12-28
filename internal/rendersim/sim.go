// Package rendersim is an offline simulator of the Render MCP server.
//
// It serves every tool in Render's catalog (internal/render/catalog.json) with
// Render's names, schemas, and annotations, so policies written against it
// apply unchanged to mcp.render.com. A core set of tools is simulated over
// seeded, in-memory data; the rest return a clear "not simulated" tool error.
// Like Render, it rejects requests without the expected API key.
//
// Everything it returns is fake: IDs contain "sim" and nothing touches Render.
package rendersim

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/render"
)

// Workspace is a Render workspace (owner).
type Workspace struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
	Type  string `json:"type"`
}

// Service is a subset of Render's service object.
type Service struct {
	ID             string         `json:"id"`
	Name           string         `json:"name"`
	Type           string         `json:"type"`
	OwnerID        string         `json:"ownerId"`
	EnvironmentID  string         `json:"environmentId"`
	Repo           string         `json:"repo"`
	Branch         string         `json:"branch"`
	AutoDeploy     string         `json:"autoDeploy"`
	Suspended      string         `json:"suspended"`
	ServiceDetails map[string]any `json:"serviceDetails"`
	DashboardURL   string         `json:"dashboardUrl"`
	CreatedAt      time.Time      `json:"createdAt"`
}

// Deploy is a subset of Render's deploy object.
type Deploy struct {
	ID         string     `json:"id"`
	Status     string     `json:"status"`
	Trigger    string     `json:"trigger"`
	Commit     Commit     `json:"commit"`
	CreatedAt  time.Time  `json:"createdAt"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
}

// Commit is the commit a deploy built.
type Commit struct {
	ID      string `json:"id"`
	Message string `json:"message"`
}

// Sim holds the simulated account state. It is safe for concurrent use.
type Sim struct {
	mu         sync.Mutex
	workspace  Workspace
	services   []Service
	deploys    map[string][]Deploy // newest first
	envVars    map[string]map[string]string
	blueprints map[string]string // id -> status
	seq        int
	now        func() time.Time
}

var seedTime = time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)

// New returns a simulator seeded with one workspace, a staging and a
// production environment, and three services.
func New() *Sim {
	s := &Sim{
		workspace:  Workspace{ID: "tea-sim0001", Name: "Writ Demo (simulated)", Email: "demo@example.com", Type: "team"},
		deploys:    map[string][]Deploy{},
		envVars:    map[string]map[string]string{},
		blueprints: map[string]string{"exs-sim0001": "planned"},
		now:        time.Now,
	}
	add := func(id, name, typ, env string) {
		s.services = append(s.services, Service{
			ID: id, Name: name, Type: typ, OwnerID: s.workspace.ID, EnvironmentID: env,
			Repo: "https://github.com/example/demo", Branch: "main", AutoDeploy: "yes",
			Suspended: "not_suspended", CreatedAt: seedTime,
			ServiceDetails: map[string]any{"url": "https://" + strings.TrimPrefix(id, "srv-") + ".onrender.com"},
			DashboardURL:   "https://dashboard.render.com/web/" + id,
		})
		finished := seedTime.Add(3 * time.Minute)
		s.deploys[id] = []Deploy{{
			ID: "dep-" + strings.TrimPrefix(id, "srv-") + "-1", Status: "live", Trigger: "new_commit",
			Commit:    Commit{ID: "4f2a9c1", Message: "Initial deploy"},
			CreatedAt: seedTime, FinishedAt: &finished,
		}}
		s.envVars[id] = map[string]string{"LOG_LEVEL": "info"}
	}
	add("srv-sim-staging-api", "api-staging", "web_service", "evm-sim-staging")
	add("srv-sim-prod-api", "api-production", "web_service", "evm-sim-production")
	add("srv-sim-prod-worker", "worker-production", "background_worker", "evm-sim-production")
	return s
}

// Server returns an MCP server exposing Render's full tool catalog.
func (s *Sim) Server() (*mcp.Server, error) {
	cat, err := render.LoadCatalog()
	if err != nil {
		return nil, err
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: "render-simulator", Version: cat.Commit}, nil)
	for _, e := range cat.Tools {
		required := e.Required()
		name := e.Name
		srv.AddTool(e.Tool(), func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := map[string]any{}
			if len(req.Params.Arguments) > 0 {
				if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
					return toolError("arguments must be a JSON object"), nil //nolint:nilerr // the agent gets a tool error
				}
			}
			for _, r := range required {
				if _, ok := args[r]; !ok {
					return toolError(fmt.Sprintf("required parameter %q is missing", r)), nil
				}
			}
			return s.call(name, args), nil
		})
	}
	return srv, nil
}

// Handler serves the simulator over streamable HTTP, requiring
// "Authorization: Bearer <apiKey>" like Render does.
func Handler(srv *mcp.Server, apiKey string) http.Handler {
	want := []byte("Bearer " + apiKey)
	return HandlerWith(srv, func(header string) bool {
		return subtle.ConstantTimeCompare([]byte(header), want) == 1
	})
}

// HandlerWith serves the simulator, accepting a request when ok approves
// its Authorization header.
func HandlerWith(srv *mcp.Server, ok func(authorization string) bool) http.Handler {
	mcpHandler := mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{JSONResponse: true},
	)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !ok(r.Header.Get("Authorization")) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("WWW-Authenticate", `Bearer realm="render-simulator"`)
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"unauthorized: missing or invalid Render API key"}` + "\n"))
			return
		}
		mcpHandler.ServeHTTP(w, r)
	})
}

func (s *Sim) call(name string, args map[string]any) *mcp.CallToolResult {
	s.mu.Lock()
	defer s.mu.Unlock()

	switch name {
	case "list_workspaces":
		return jsonResult([]Workspace{s.workspace})
	case "get_selected_workspace":
		return jsonResult(s.workspace)
	case "select_workspace":
		if str(args, "ownerID") != s.workspace.ID {
			return toolError(fmt.Sprintf("workspace %q not found", str(args, "ownerID")))
		}
		return textResult("Selected workspace " + s.workspace.ID)
	case "list_services":
		return jsonResult(s.services)
	case "get_service":
		svc, ok := s.service(str(args, "serviceId"))
		if !ok {
			return notFound("service", str(args, "serviceId"))
		}
		return jsonResult(svc)
	case "list_deploys":
		id := str(args, "serviceId")
		if _, ok := s.service(id); !ok {
			return notFound("service", id)
		}
		deps := s.deploys[id]
		if n := num(args, "limit", 10); n < len(deps) {
			deps = deps[:n]
		}
		return jsonResult(deps)
	case "get_deploy":
		for _, d := range s.deploys[str(args, "serviceId")] {
			if d.ID == str(args, "deployId") {
				return jsonResult(d)
			}
		}
		return notFound("deploy", str(args, "deployId"))
	case "trigger_deploy":
		id := str(args, "serviceId")
		if _, ok := s.service(id); !ok {
			return notFound("service", id)
		}
		s.seq++
		d := Deploy{
			ID:     fmt.Sprintf("dep-%s-%d", strings.TrimPrefix(id, "srv-"), len(s.deploys[id])+1),
			Status: "created", Trigger: "api",
			Commit:    Commit{ID: "4f2a9c1", Message: "Initial deploy"},
			CreatedAt: s.now().UTC(),
		}
		s.deploys[id] = append([]Deploy{d}, s.deploys[id]...)
		return jsonResult(d)
	case "update_environment_variables":
		return s.updateEnvVars(args)
	case "list_logs":
		return jsonResult(map[string]any{
			"logs": []map[string]any{
				{"timestamp": seedTime.Format(time.RFC3339), "level": "info", "message": "server listening on :10000 (simulated)"},
				{"timestamp": seedTime.Add(time.Second).Format(time.RFC3339), "level": "info", "message": "GET /healthz 200 (simulated)"},
			},
			"hasMore": false,
		})
	case "approve_blueprint":
		id := str(args, "blueprintId")
		if _, ok := s.blueprints[id]; !ok {
			return notFound("blueprint", id)
		}
		s.blueprints[id] = "applied"
		return jsonResult(map[string]string{"blueprintId": id, "status": "applied"})
	}
	return toolError(fmt.Sprintf("rendersim: %s is not simulated. The tool is listed so policies "+
		"can be tested against Render's real catalog; use %s for real behavior.", name, render.Endpoint))
}

func (s *Sim) updateEnvVars(args map[string]any) *mcp.CallToolResult {
	id := str(args, "serviceId")
	if _, ok := s.service(id); !ok {
		return notFound("service", id)
	}
	raw, _ := args["envVars"].([]any)
	vars := map[string]string{}
	if b, _ := args["replace"].(bool); !b {
		for k, v := range s.envVars[id] {
			vars[k] = v
		}
	}
	for _, item := range raw {
		m, _ := item.(map[string]any)
		k, _ := m["key"].(string)
		v, _ := m["value"].(string)
		if k == "" {
			return toolError("each envVars item needs a non-empty key")
		}
		vars[k] = v
	}
	s.envVars[id] = vars
	keys := make([]string, 0, len(vars))
	for k := range vars {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	// Like Render's MCP server, never echo secret values back into the
	// agent's context.
	return jsonResult(map[string]any{"serviceId": id, "keys": keys})
}

func (s *Sim) service(id string) (Service, bool) {
	i := slices.IndexFunc(s.services, func(x Service) bool { return x.ID == id })
	if i < 0 {
		return Service{}, false
	}
	return s.services[i], true
}

func str(args map[string]any, key string) string {
	v, _ := args[key].(string)
	return v
}

func num(args map[string]any, key string, def int) int {
	if v, ok := args[key].(float64); ok && v > 0 {
		return int(v)
	}
	return def
}

// Render's MCP server returns JSON as text content, not structured content.
func jsonResult(v any) *mcp.CallToolResult {
	b, err := json.Marshal(v)
	if err != nil {
		return toolError(err.Error())
	}
	return textResult(string(b))
}

func textResult(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}

func toolError(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}

func notFound(kind, id string) *mcp.CallToolResult {
	return toolError(fmt.Sprintf("%s %q not found", kind, id))
}
