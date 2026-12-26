package lab

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/approval"
	"github.com/brian-schoonmaker/writ/internal/audit"
	"github.com/brian-schoonmaker/writ/internal/fakeupstream"
	"github.com/brian-schoonmaker/writ/internal/policy"
	"github.com/brian-schoonmaker/writ/internal/render"
	"github.com/brian-schoonmaker/writ/internal/rendersim"
	"github.com/brian-schoonmaker/writ/internal/stack"
	"github.com/brian-schoonmaker/writ/internal/upstream"
	"github.com/brian-schoonmaker/writ/policies"
)

// Sandbox is a running gateway built from a Setup, with its own temporary
// directory, upstream, policy, tokens, approvals, and audit log.
type Sandbox struct {
	Setup *Setup
	// URL is the gateway's MCP endpoint (on 127.0.0.1).
	URL string

	stack     *stack.Stack
	profile   policy.Profile
	dir       string
	auditPath string
	approvals *approval.Store
	agents    map[string]agentToken
	servers   []*http.Server
	revision  string
}

type agentToken struct {
	token, id string
}

// staticToken is the sandbox's fixed upstream credential.
type staticToken string

func (t staticToken) Token(context.Context) (string, error) { return string(t), nil }

// Start builds and starts a sandbox. Close it when done.
// servers holds the real MCP servers it may use; nil for none.
func Start(ctx context.Context, setup *Setup, servers *Servers, log *slog.Logger) (_ *Sandbox, err error) {
	if err := setup.Validate(); err != nil {
		return nil, err
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	dir, err := os.MkdirTemp("", "writ-lab-"+setup.Name+"-")
	if err != nil {
		return nil, err
	}
	sb := &Sandbox{Setup: setup, dir: dir, agents: map[string]agentToken{}}
	defer func() {
		if err != nil {
			sb.Close()
		}
	}()

	var up upstream.Upstream
	isRender := setup.Upstream.Kind == UpstreamRenderSim
	if setup.Upstream.Real() {
		up, isRender, err = servers.open(setup.Upstream)
	} else {
		up, err = sb.startUpstream(setup.Upstream)
	}
	if err != nil {
		return nil, fmt.Errorf("upstream: %w", err)
	}
	sb.profile = policy.AnnotationProfile{}
	if isRender {
		sb.profile = render.Profile()
	}
	sb.profile = policy.Overrides{Base: sb.profile, Tools: setup.Upstream.ToolClasses}

	sb.auditPath = filepath.Join(dir, "audit.db")
	sb.stack, err = stack.Open(ctx, stack.Config{
		Upstream: up, Render: isRender, ToolClasses: setup.Upstream.ToolClasses,
		AuditDB: sb.auditPath, IdentityDir: dir,
		Policy: func(ctx context.Context) (o *policy.OPA, err error) {
			o, sb.revision, err = startPolicy(ctx, setup)
			return o, err
		},
		Log: log,
	})
	if err != nil {
		return nil, err
	}

	timeout, maxTimeout := 2*time.Minute, time.Hour
	if d := setup.Approvals.Timeout.Duration; d > 0 {
		timeout = d
	}
	if d := setup.Approvals.MaxTimeout.Duration; d > 0 {
		maxTimeout = d
	}
	sb.approvals = approval.NewStore()
	sb.stack.Gateway.EnableApprovals(sb.approvals, timeout, maxTimeout)

	for _, a := range setup.Agents {
		g := a.grant()
		g.IssuedBy = "writ-lab"
		tok, rec, err := sb.stack.Issuer.Issue(ctx, g)
		if err != nil {
			return nil, fmt.Errorf("agent %s: %w", a.Name, err)
		}
		sb.agents[a.Name] = agentToken{token: tok, id: rec.ID}
	}

	if setup.Upstream.Real() {
		// Once, without retries: a wrong address should say so now. The time
		// allows for a command that downloads itself first (npx, uvx).
		readyCtx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		if err := sb.stack.Gateway.Sync(readyCtx); err != nil {
			log.Warn("couldn't connect to the setup's server", "setup", setup.Name, "server", up.Name(), "error", err)
			return nil, connectError(readyCtx, up.Name(), err)
		}
	} else {
		readyCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		if err := sb.stack.Gateway.WaitReady(readyCtx); err != nil {
			return nil, err
		}
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp", sb.stack.Gateway.HTTPHandler(sb.stack.Issuer))
	if sb.URL, err = sb.serve(mux); err != nil {
		return nil, err
	}
	sb.URL += "/mcp"
	return sb, nil
}

func (sb *Sandbox) startUpstream(spec UpstreamSpec) (upstream.Upstream, error) {
	switch spec.Kind {
	case UpstreamRenderSim:
		srv, err := rendersim.New().Server()
		if err != nil {
			return nil, err
		}
		key := "rnd_lab_" + randomHex(12)
		base, err := sb.serve(rendersim.Handler(srv, key))
		if err != nil {
			return nil, err
		}
		return render.NewUpstream(render.Options{Endpoint: base + "/mcp", Credentials: staticToken(key)}), nil
	case UpstreamFake:
		srv := fakeupstream.NewServer(fakeupstream.NewStore())
		base, err := sb.serve(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil))
		if err != nil {
			return nil, err
		}
		return &upstream.HTTP{ID: spec.PolicyName(), Endpoint: base + "/mcp"}, nil
	}
	return nil, fmt.Errorf("unknown upstream kind %q", spec.Kind)
}

// serve runs h on a free loopback port and returns its base URL.
func (sb *Sandbox) serve(h http.Handler) (string, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	hs := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	sb.servers = append(sb.servers, hs)
	go func() { _ = hs.Serve(ln) }()
	return "http://" + ln.Addr().String(), nil
}

// startPolicy starts embedded OPA on Writ's own Rego with the default
// settings and the setup's merged over them.
func startPolicy(ctx context.Context, setup *Setup) (*policy.OPA, string, error) {
	data, err := setup.Settings()
	if err != nil {
		return nil, "", err
	}
	overlay, err := policies.WithData(data)
	if err != nil {
		return nil, "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return policy.NewOPAFromFS(ctx, overlay, "writ-lab-"+setup.Name)
}

// PolicyData is Writ's default settings with spec.Data merged in, as JSON.
func PolicyData(spec PolicySpec) ([]byte, error) {
	b, err := fs.ReadFile(policies.FS, "writ/data.json")
	if err != nil {
		return nil, err
	}
	var base map[string]any
	if err := json.Unmarshal(b, &base); err != nil {
		return nil, err
	}
	return json.MarshalIndent(policy.MergeSettings(base, spec.Data), "", "  ")
}

// Settings are the policy settings the setup's gateway uses. A real server is
// read-only until the setup says otherwise, by setting its mode.
func (s *Setup) Settings() ([]byte, error) {
	if !s.Upstream.Real() {
		return PolicyData(s.Policy)
	}
	name := s.Upstream.PolicyName()
	mode := any("readonly")
	if ups, ok := s.Policy.Data["upstreams"].(map[string]any); ok {
		if u, ok := ups[name].(map[string]any); ok && u["mode"] != nil {
			mode = u["mode"]
		}
	}
	// Last, so removing the mode (null), or everything above it, means
	// read-only too.
	data := policy.MergeSettings(s.Policy.Data, nil)
	ups, _ := data["upstreams"].(map[string]any)
	u, _ := ups[name].(map[string]any)
	data["upstreams"] = policy.MergeSettings(ups, map[string]any{name: policy.MergeSettings(u, map[string]any{"mode": mode})})
	return PolicyData(PolicySpec{Data: data})
}

// Close stops the sandbox and deletes its directory.
func (sb *Sandbox) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, hs := range sb.servers {
		_ = hs.Shutdown(ctx)
	}
	if sb.stack != nil {
		_ = sb.stack.Close()
	}
	_ = os.RemoveAll(sb.dir)
}

// PolicyRevision is the revision of the sandbox's policy bundle.
func (sb *Sandbox) PolicyRevision() string { return sb.revision }

// Audit is the sandbox's audit log.
func (sb *Sandbox) Audit() *audit.SQLite { return sb.stack.Audit }

// Approvals is the sandbox's approval queue.
func (sb *Sandbox) Approvals() *approval.Store { return sb.approvals }

// errUnknownAgent is returned for a call as an agent the setup doesn't declare.
var errUnknownAgent = errors.New("not an agent in the setup")

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
