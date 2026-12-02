// Package labapi serves the scenario lab's HTTP API (/api/v1), which the
// lab's web console uses and scripts can too. It's described by
// openapi.yaml, served at /api/v1/openapi.yaml.
//
// Setups and scenarios are files in a lab.Workspace; the API reads, writes,
// validates, and runs them. Runs execute in sandboxed gateways
// (lab.RunWith) and stream their steps as server-sent events.
//
// The API can create agents' tokens and approve calls inside its
// sandboxes, and it writes files, so it's an admin surface. Until it has
// sign-in it serves loopback only, and guards against browsers being used
// against it: requests must name a loopback Host (no DNS rebinding), and
// writes must be JSON (no cross-site form posts) with a matching Origin.
package labapi

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"

	"github.com/brian-schoonmaker/writ/internal/lab"
)

//go:embed openapi.yaml
var openAPI []byte

// Server is the lab API.
type Server struct {
	WS    *lab.Workspace
	Spans *lab.SpanRecorder
	Log   *slog.Logger
	// Version is reported by /api/v1/health.
	Version string

	runs    runStore
	catMu   sync.Mutex
	catalog map[string][]lab.Tool
}

// Handler returns the API's routes under /api/v1, guarded.
func (s *Server) Handler() http.Handler {
	if s.Log == nil {
		s.Log = slog.New(slog.DiscardHandler)
	}
	mux := http.NewServeMux()
	for _, r := range s.routes() {
		mux.HandleFunc(r.pattern, r.handler)
	}
	return guard(mux)
}

type route struct {
	pattern string
	handler http.HandlerFunc
}

// routes is every endpoint. A test checks each is in openapi.yaml.
func (s *Server) routes() []route {
	return []route{
		{"GET /api/v1/health", s.health},
		{"GET /api/v1/openapi.yaml", s.openapi},
		{"GET /api/v1/upstreams", s.upstreams},
		{"GET /api/v1/upstreams/{kind}/tools", s.tools},
		{"GET /api/v1/policy/defaults", s.policyDefaults},
		{"POST /api/v1/policy/preview", s.policyPreview},
		{"POST /api/v1/validate", s.validate},
		{"GET /api/v1/setups", s.listSetups},
		{"GET /api/v1/setups/{name}", s.getSetup},
		{"PUT /api/v1/setups/{name}", s.putSetup},
		{"DELETE /api/v1/setups/{name}", s.deleteSetup},
		{"GET /api/v1/scenarios", s.listScenarios},
		{"GET /api/v1/scenarios/{name}", s.getScenario},
		{"PUT /api/v1/scenarios/{name}", s.putScenario},
		{"DELETE /api/v1/scenarios/{name}", s.deleteScenario},
		{"POST /api/v1/runs", s.startRun},
		{"GET /api/v1/runs", s.listRuns},
		{"GET /api/v1/runs/{id}", s.getRun},
		{"GET /api/v1/runs/{id}/events", s.runEvents},
		{"POST /api/v1/runs/{id}/decisions", s.decide},
		{"GET /api/v1/traces/{traceId}", s.trace},
	}
}

// --- responses ---

// apiError is every error response: a message, and for invalid files, each
// problem on its own line.
type apiError struct {
	Error    string   `json:"error"`
	Problems []string `json:"problems,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, apiError{Error: msg})
}

// writeInvalid reports validation problems (joined errors, one per line).
func writeInvalid(w http.ResponseWriter, err error) {
	writeJSON(w, http.StatusUnprocessableEntity, apiError{Error: "invalid", Problems: problems(err)})
}

func problems(err error) []string {
	var out []string
	for _, line := range strings.Split(err.Error(), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out
}

// writeLabError maps workspace errors to statuses.
func writeLabError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, lab.ErrNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, lab.ErrInUse), errors.Is(err, lab.ErrConflict):
		writeError(w, http.StatusConflict, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

const maxBody = 1 << 20

// readJSON decodes a request body strictly.
func readJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("request body: %w", err)
	}
	return nil
}

// --- guard ---

// guard protects a loopback-only API from browsers pointed at it by other
// sites: the Host must be loopback (DNS rebinding), and state-changing
// requests must be JSON (which cross-site forms can't send without a CORS
// preflight we never answer) from the same origin.
func guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "no-store")
		if !loopbackHost(r.Host) {
			writeError(w, http.StatusForbidden, "the lab API answers only to localhost (Host "+r.Host+")")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if ct := r.Header.Get("Content-Type"); r.Method != http.MethodDelete && !strings.HasPrefix(ct, "application/json") {
				writeError(w, http.StatusUnsupportedMediaType, "send JSON (Content-Type: application/json)")
				return
			}
			if o := r.Header.Get("Origin"); o != "" && o != "http://"+r.Host && o != "https://"+r.Host {
				writeError(w, http.StatusForbidden, "cross-origin request refused")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func loopbackHost(hostport string) bool {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = hostport
	}
	host = strings.Trim(host, "[]")
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// --- small endpoints ---

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": s.Version, "apiVersion": lab.APIVersion})
}

func (s *Server) openapi(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/yaml")
	_, _ = w.Write(openAPI)
}

func (s *Server) upstreams(w http.ResponseWriter, _ *http.Request) {
	type kind struct {
		Kind        string `json:"kind"`
		Description string `json:"description"`
	}
	writeJSON(w, http.StatusOK, map[string]any{"upstreams": []kind{
		{lab.UpstreamRenderSim, "The offline Render simulator: Render's full tool catalog, three services in staging and production."},
		{lab.UpstreamFake, "A generic fake server: read, write, destructive, and unannotated tools."},
	}})
}

func (s *Server) tools(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	known := false
	for _, k := range lab.UpstreamKinds {
		known = known || k == kind
	}
	if !known {
		writeError(w, http.StatusNotFound, "unknown upstream kind "+kind)
		return
	}
	s.catMu.Lock()
	defer s.catMu.Unlock()
	if s.catalog == nil {
		s.catalog = map[string][]lab.Tool{}
	}
	tools, ok := s.catalog[kind]
	if !ok {
		var err error
		if tools, err = lab.Catalog(r.Context(), kind); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.catalog[kind] = tools
	}
	writeJSON(w, http.StatusOK, map[string]any{"kind": kind, "tools": tools})
}

func (s *Server) policyDefaults(w http.ResponseWriter, _ *http.Request) {
	b, err := lab.PolicyData(lab.PolicySpec{})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]json.RawMessage{"data": b})
}

func (s *Server) policyPreview(w http.ResponseWriter, r *http.Request) {
	var spec lab.PolicySpec
	if err := readJSON(r, &spec); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	b, err := lab.PolicyData(spec)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]json.RawMessage{"data": b})
}

// validate checks a setup or scenario without saving it, for editors:
// {"yaml": "..."} or the file's JSON form.
func (s *Server) validate(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var wrapped struct {
		YAML *string `json:"yaml"`
	}
	if json.Unmarshal(body, &wrapped) == nil && wrapped.YAML != nil {
		body = []byte(*wrapped.YAML)
	}
	kind, err := lab.Kind(body)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "problems": problems(err)})
		return
	}
	var verr error
	var parsed any
	switch kind {
	case lab.KindSetup:
		parsed, verr = lab.ParseSetup(body)
	case lab.KindScenario:
		var sc *lab.Scenario
		sc, verr = lab.ParseScenario(body)
		if verr == nil {
			if _, err := s.WS.ResolveSetup(sc.Setup); err != nil {
				verr = fmt.Errorf("setup %q: no such setup in the workspace", sc.Setup)
			}
		}
		parsed = sc
	default:
		verr = fmt.Errorf("kind %q: want Setup or Scenario", kind)
	}
	if verr != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "kind": kind, "problems": problems(verr)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "kind": kind, "parsed": parsed})
}

func (s *Server) trace(w http.ResponseWriter, r *http.Request) {
	if s.Spans == nil {
		writeError(w, http.StatusNotFound, "tracing is off")
		return
	}
	spans := s.Spans.Trace(r.PathValue("traceId"))
	if len(spans) == 0 {
		writeError(w, http.StatusNotFound, "no such trace (the lab keeps recent traces only)")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"traceId": r.PathValue("traceId"), "spans": spans})
}
