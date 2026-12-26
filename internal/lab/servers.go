package lab

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"sync"

	"sigs.k8s.io/yaml"

	"github.com/brian-schoonmaker/writ/internal/httpx"
	"github.com/brian-schoonmaker/writ/internal/render"
	"github.com/brian-schoonmaker/writ/internal/upstream"
)

// Servers are the real MCP servers setups may use. The operator lists some
// in a file when the lab starts; those can be commands and can have
// credentials. Setups only name them, so whoever edits a setup can neither
// run a program nor send a credential somewhere else.
//
// A nil *Servers has none and allows no URLs.
type Servers struct {
	// AllowURLs lets setups name any streamable HTTP server by URL. It makes
	// the lab connect wherever an editor says.
	AllowURLs bool

	list []Server

	mu     sync.Mutex
	tokens map[string]string // by exact URL
}

// Server is one listed server: a URL or a command.
type Server struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Preset "render" uses Render's tool classes and target lookups, with
	// Render's own URL and $RENDER_API_KEY by default.
	Preset string `json:"preset,omitempty"`

	URL string `json:"url,omitempty"`
	// TokenEnv is the environment variable holding the bearer token.
	TokenEnv string `json:"tokenEnv,omitempty"`

	// Command is the program and its arguments, speaking MCP over stdio.
	Command []string `json:"command,omitempty"`
	// Env names variables of the lab's environment to pass to the command,
	// which otherwise gets only PATH, HOME, and the like.
	Env []string `json:"env,omitempty"`
}

// LoadServers reads a -servers file. Everything it refers to must exist, so
// a mistake shows when the lab starts and not in the middle of a run.
func LoadServers(path string) (*Servers, error) {
	b, err := os.ReadFile(path) //nolint:gosec // named by the operator
	if err != nil {
		return nil, err
	}
	var f struct {
		Servers []Server `json:"servers"`
	}
	if err := yaml.UnmarshalStrict(b, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	var errs []error
	seen := map[string]bool{}
	for i := range f.Servers {
		sv := &f.Servers[i]
		if err := sv.check(); err != nil {
			errs = append(errs, fmt.Errorf("%s: servers[%d] (%s): %w", path, i, sv.Name, err))
		}
		if seen[sv.Name] {
			errs = append(errs, fmt.Errorf("%s: servers[%d]: duplicate name %q", path, i, sv.Name))
		}
		seen[sv.Name] = true
	}
	return &Servers{list: f.Servers}, errors.Join(errs...)
}

func (sv *Server) check() error {
	if !nameRE.MatchString(sv.Name) {
		return errors.New("name: want lowercase letters, digits, and dashes")
	}
	if len(sv.Command) > 0 {
		if sv.URL != "" || sv.TokenEnv != "" || sv.Preset != "" {
			return errors.New("command doesn't go with url, tokenEnv, or preset (pass variables with env)")
		}
		for _, name := range sv.Env {
			if _, ok := os.LookupEnv(name); !ok {
				return fmt.Errorf("env: $%s is not set", name)
			}
		}
		if _, err := exec.LookPath(sv.Command[0]); err != nil {
			return fmt.Errorf("command: %w", err)
		}
		return nil
	}
	if len(sv.Env) > 0 {
		return errors.New("env goes with command; use tokenEnv for a url")
	}
	switch sv.Preset {
	case "":
		if sv.URL == "" {
			return errors.New("needs a url or a command")
		}
	case "render":
		if sv.Name != render.UpstreamName {
			return fmt.Errorf("preset render: the name must be %s, which its policy settings go by", render.UpstreamName)
		}
		if sv.URL == "" {
			sv.URL = render.Endpoint
		}
		if sv.TokenEnv == "" {
			sv.TokenEnv = render.TokenEnv
		}
	default:
		return fmt.Errorf("preset %q: want render", sv.Preset)
	}
	if err := checkURL(sv.URL); err != nil {
		return fmt.Errorf("url: %w", err)
	}
	if sv.TokenEnv != "" {
		if os.Getenv(sv.TokenEnv) == "" {
			return fmt.Errorf("tokenEnv: $%s is not set", sv.TokenEnv)
		}
		return mayCarryToken(sv.URL)
	}
	return nil
}

// mayCarryToken refuses to send a token unencrypted, except to this machine.
func mayCarryToken(raw string) error {
	if u, err := url.Parse(raw); err != nil || (u.Scheme != "https" && !httpx.Loopback(u.Host)) {
		return errors.New("a token needs https (plain http is fine only on this machine)")
	}
	return nil
}

// ServerInfo is what people may know about a listed server: not its URL,
// arguments, or variables, which can hold secrets.
type ServerInfo struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Type is url or command.
	Type string `json:"type"`
}

// List describes the listed servers.
func (s *Servers) List() []ServerInfo {
	out := []ServerInfo{}
	if s == nil {
		return out
	}
	for _, sv := range s.list {
		t := "url"
		if len(sv.Command) > 0 {
			t = "command"
		}
		out = append(out, ServerInfo{Name: sv.Name, Description: sv.Description, Type: t})
	}
	return out
}

// SetToken keeps a bearer token for the server at exactly this URL, in
// memory only. An empty token forgets it.
func (s *Servers) SetToken(rawURL, token string) error {
	if s == nil || !s.AllowURLs {
		return errNoURLs
	}
	if err := checkURL(rawURL); err != nil {
		return fmt.Errorf("url: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if token == "" {
		delete(s.tokens, rawURL)
		return nil
	}
	if err := mayCarryToken(rawURL); err != nil {
		return err
	}
	if s.tokens == nil {
		s.tokens = map[string]string{}
	}
	s.tokens[rawURL] = token
	return nil
}

// TokenURLs are the URLs a token is kept for.
func (s *Servers) TokenURLs() []string {
	out := []string{}
	if s == nil {
		return out
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for u := range s.tokens {
		out = append(out, u)
	}
	slices.Sort(out)
	return out
}

var errNoURLs = errors.New("this lab doesn't connect to servers by URL; its operator can list servers (-servers) or allow URLs (-allow-urls)")

// Check says why the lab can't use an upstream, or nil.
func (s *Servers) Check(spec UpstreamSpec) error {
	switch spec.Kind {
	case UpstreamURL:
		if s == nil || !s.AllowURLs {
			return errNoURLs
		}
	case UpstreamServer:
		if s.find(spec.Name) == nil {
			return fmt.Errorf("this lab has no server named %q; its operator lists servers in the -servers file", spec.Name)
		}
	}
	return nil
}

func (s *Servers) find(name string) *Server {
	if s == nil {
		return nil
	}
	for i := range s.list {
		if s.list[i].Name == name {
			return &s.list[i]
		}
	}
	return nil
}

// open returns the upstream for a real server, and whether it has Render's
// tool classes and lookups.
func (s *Servers) open(spec UpstreamSpec) (upstream.Upstream, bool, error) {
	if err := s.Check(spec); err != nil {
		return nil, false, err
	}
	if spec.Kind == UpstreamURL {
		s.mu.Lock()
		token := s.tokens[spec.URL]
		s.mu.Unlock()
		h := &upstream.HTTP{ID: spec.PolicyName(), Endpoint: spec.URL, Client: serverClient(token != "")}
		if token != "" {
			h.Credentials = staticToken(token)
		}
		return h, false, nil
	}
	sv := s.find(spec.Name)
	if len(sv.Command) > 0 {
		return &upstream.Command{ID: sv.Name, Argv: sv.Command, PassEnv: sv.Env}, false, nil
	}
	h := &upstream.HTTP{ID: sv.Name, Endpoint: sv.URL, Client: serverClient(sv.TokenEnv != "")}
	if sv.TokenEnv != "" {
		h.Credentials = upstream.EnvToken{Var: sv.TokenEnv}
	}
	return h, sv.Preset == "render", nil
}

// serverClient doesn't follow redirects: the credential is added to every
// request, so following one would hand it to whoever is redirected to.
func serverClient(hasToken bool) *http.Client {
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return errRedirect
	}}
	if !hasToken {
		c.Transport = wantsToken{http.DefaultTransport}
	}
	return c
}

var (
	errRedirect   = errors.New("the server redirects elsewhere; use the final URL")
	errWantsToken = errors.New("the server wants a token")
)

// wantsToken turns a 401 or 403 into an error that says what's missing.
type wantsToken struct{ next http.RoundTripper }

func (w wantsToken) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := w.next.RoundTrip(r)
	if err == nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
		_ = resp.Body.Close()
		return nil, errWantsToken
	}
	return resp, err
}

// connectError explains a failed connection without quoting the server or
// its URL, which can hold a key. The lab's log has the whole error.
func connectError(ctx context.Context, name string, err error) error {
	why := upstream.Cause(err)
	var notFound *exec.Error
	switch {
	case errors.Is(err, errWantsToken):
		why = errWantsToken.Error()
	case errors.Is(err, errRedirect):
		why = errRedirect.Error()
	case errors.Is(err, upstream.ErrUnauthorized):
		why = "the server refused the token"
	case errors.As(err, &notFound):
		why = notFound.Error()
	case ctx.Err() != nil:
		why = "timed out"
	case why == "the request failed", why == "the connection closed":
		why = "it didn't answer as an MCP server; check the address (streamable HTTP, often ending in /mcp) or the command"
	}
	return fmt.Errorf("couldn't connect to %s: %s (the lab's log has the details)", name, why)
}
