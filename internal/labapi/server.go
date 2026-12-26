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
	"net/http"
	"strings"
	"sync"

	"github.com/brian-schoonmaker/writ/internal/httpx"
	"github.com/brian-schoonmaker/writ/internal/lab"
	"github.com/brian-schoonmaker/writ/internal/policy"
	"github.com/brian-schoonmaker/writ/internal/webui"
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

	// Servers are the real MCP servers setups may use (nil: none).
	Servers *lab.Servers

	// Auth, if set, requires sign-in and checks every request against the
	// lab policy; nil serves everyone who can reach it (loopback only).
	Auth *Auth

	// Sites are linked to from the console.
	Sites []webui.Link

	runs    runStore
	catMu   sync.Mutex
	catalog map[string][]lab.Tool
}

// Handler serves the API (/api/v1) and, with Auth, sign-in (/auth), guarded.
func (s *Server) Handler() http.Handler {
	if s.Log == nil {
		s.Log = slog.New(slog.DiscardHandler)
	}
	mux := http.NewServeMux()
	for _, r := range s.routes() {
		mux.HandleFunc(r.pattern, s.authorize(r.action, r.handler))
	}
	host := ""
	if s.Auth != nil {
		if s.Auth.Log == nil {
			s.Auth.Log = s.Log
		}
		s.Auth.register(mux)
		host = s.Auth.BaseURL.Host
	}
	return guard(host, mux)
}

type route struct {
	pattern string
	// action is what the lab policy must allow ("" for public endpoints).
	action  string
	handler http.HandlerFunc
}

// routes is every endpoint. A test checks each is in openapi.yaml.
func (s *Server) routes() []route {
	const view, edit, run, decide = policy.LabView, policy.LabEdit, policy.LabRun, policy.LabDecide
	return []route{
		{"GET /api/v1/health", "", s.health},
		{"GET /api/v1/openapi.yaml", "", s.openapi},
		{"GET /api/v1/me", "", s.me},
		{"GET /api/v1/upstreams", view, s.upstreams},
		{"GET /api/v1/upstreams/{kind}/tools", view, s.tools},
		{"POST /api/v1/upstreams/connect", run, s.connect},
		{"PUT /api/v1/upstreams/token", edit, s.setToken},
		{"GET /api/v1/policy/defaults", view, s.policyDefaults},
		{"POST /api/v1/policy/preview", view, s.policyPreview},
		{"POST /api/v1/validate", view, s.validate},
		{"POST /api/v1/yaml", view, s.preview},
		{"GET /api/v1/file", view, s.getFile},
		{"PUT /api/v1/file", edit, s.putFile},
		{"GET /api/v1/setups", view, s.listSetups},
		{"GET /api/v1/setups/{name}", view, s.getSetup},
		{"PUT /api/v1/setups/{name}", edit, s.putSetup},
		{"DELETE /api/v1/setups/{name}", edit, s.deleteSetup},
		{"POST /api/v1/setups/{name}/rename", edit, s.renameSetup},
		{"GET /api/v1/scenarios", view, s.listScenarios},
		{"GET /api/v1/scenarios/{name}", view, s.getScenario},
		{"PUT /api/v1/scenarios/{name}", edit, s.putScenario},
		{"DELETE /api/v1/scenarios/{name}", edit, s.deleteScenario},
		{"POST /api/v1/scenarios/{name}/rename", edit, s.renameScenario},
		{"POST /api/v1/runs", run, s.startRun},
		{"GET /api/v1/runs", view, s.listRuns},
		{"GET /api/v1/runs/{id}", view, s.getRun},
		{"GET /api/v1/runs/{id}/events", view, s.runEvents},
		{"POST /api/v1/runs/{id}/cancel", run, s.cancelRun},
		{"POST /api/v1/runs/{id}/decisions", decide, s.decide},
		{"GET /api/v1/traces/{traceId}", view, s.trace},
	}
}

// authorize requires a signed-in person whom the lab policy allows to take
// action. Without Auth (loopback, local development) everyone may.
func (s *Server) authorize(action string, next http.HandlerFunc) http.HandlerFunc {
	if action == "" {
		return next
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if s.Auth == nil {
			next(w, r)
			return
		}
		u, ok := s.Auth.user(r)
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "sign in to use the lab", "login": "/auth/login"})
			return
		}
		if allowed, reasons := s.Auth.may(r.Context(), u, action); !allowed {
			writeJSON(w, http.StatusForbidden, apiError{Error: "not allowed to " + action, Problems: reasons})
			return
		}
		next(w, r.WithContext(withUser(r.Context(), u)))
	}
}

// me says how the lab is running and what the visitor may do, so the
// console can show the right controls.
func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	can := map[string]bool{}
	if s.Auth == nil {
		for _, a := range policy.LabActions {
			can[a] = true
		}
		writeJSON(w, http.StatusOK, map[string]any{"mode": "local", "can": can, "sites": nonNil(s.Sites)})
		return
	}
	u, ok := s.Auth.user(r)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"mode": "oidc", "can": can, "login": "/auth/login"})
		return
	}
	for _, a := range policy.LabActions {
		can[a], _ = s.Auth.may(r.Context(), u, a)
	}
	writeJSON(w, http.StatusOK, map[string]any{"mode": "oidc", "user": u, "can": can, "sites": nonNil(s.Sites)})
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
func readJSON(r *http.Request, v any) error { return strictJSON(r.Body, v) }

func strictJSON(body io.Reader, v any) error {
	dec := json.NewDecoder(io.LimitReader(body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("request body: %w", err)
	}
	return nil
}

// --- guard ---

// guard protects the API from browsers pointed at it by other sites: the
// Host must be loopback or the lab's public host (no DNS rebinding), and
// state-changing requests must be JSON (which cross-site forms can't send
// without a CORS preflight we never answer) from the same origin. With
// sign-in, that also keeps other sites from riding the session cookie
// (which is SameSite=Lax as well).
func guard(publicHost string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "no-store")
		if !httpx.Loopback(r.Host) && (publicHost == "" || !strings.EqualFold(r.Host, publicHost)) {
			writeError(w, http.StatusForbidden, "the lab doesn't answer to Host "+r.Host)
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
	writeJSON(w, http.StatusOK, map[string]any{"servers": s.Servers.List(), "urls": s.Servers != nil && s.Servers.AllowURLs, "tokens": s.Servers.TokenURLs(), "upstreams": []kind{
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
		if tools, err = lab.Catalog(r.Context(), lab.UpstreamSpec{Kind: kind}, nil, s.Log); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.catalog[kind] = tools
	}
	writeJSON(w, http.StatusOK, map[string]any{"kind": kind, "tools": tools})
}

// connect tries an upstream as a run would, and lists its tools with how
// Writ classifies each. It calls none of them. Starting a real server needs
// the right to run, not just to view.
func (s *Server) connect(w http.ResponseWriter, r *http.Request) {
	var spec lab.UpstreamSpec
	if err := readJSON(r, &spec); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	tools, err := lab.Catalog(r.Context(), spec, s.Servers, s.Log)
	if err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, apiError{Error: "couldn't connect", Problems: problems(err)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tools": tools})
}

// setToken keeps a token for a server used by URL, in memory. Nothing
// returns it, and it's only ever sent to that URL.
func (s *Server) setToken(w http.ResponseWriter, r *http.Request) {
	var in struct {
		URL   string `json:"url"`
		Token string `json:"token"`
	}
	if err := readJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.Servers.SetToken(in.URL, in.Token); err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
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
	var in struct {
		lab.PolicySpec
		Upstream lab.UpstreamSpec `json:"upstream"`
	}
	if err := readJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	b, err := (&lab.Setup{Upstream: in.Upstream, Policy: in.PolicySpec}).Settings()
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
	if text := yamlIn(body); text != nil {
		body = text
	}
	kind, err := lab.Kind(body)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "problems": problems(err)})
		return
	}
	var verr error
	var parsed any
	warnings := []string{}
	switch kind {
	case lab.KindSetup:
		var st *lab.Setup
		if st, verr = lab.ParseSetup(body); verr == nil {
			warnings = append(warnings, st.Warnings()...)
			if err := s.Servers.Check(st.Upstream); err != nil {
				warnings = append(warnings, err.Error())
			}
		}
		parsed = st
	case lab.KindScenario:
		var sc *lab.Scenario
		sc, verr = lab.ParseScenario(body)
		if verr == nil {
			if st, err := s.WS.ResolveSetup(sc.Setup); err != nil {
				verr = fmt.Errorf("setup %q: no such setup in the workspace", sc.Setup)
			} else {
				verr = sc.CheckAgents(st)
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
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "kind": kind, "parsed": parsed, "warnings": warnings})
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
