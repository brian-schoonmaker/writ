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
	"github.com/brian-schoonmaker/writ/internal/identity"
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
func Start(ctx context.Context, setup *Setup, log *slog.Logger) (_ *Sandbox, err error) {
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

	up, err := sb.startUpstream(setup.Upstream.Kind)
	if err != nil {
		return nil, fmt.Errorf("upstream: %w", err)
	}

	sb.auditPath = filepath.Join(dir, "audit.db")
	sb.stack, err = stack.Open(ctx, stack.Config{
		Upstream: up, Render: setup.Upstream.Kind == UpstreamRenderSim,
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
		tok, rec, err := sb.stack.Issuer.Issue(ctx, identity.Grant{
			Agent: a.Name, OnBehalfOf: a.OnBehalfOf, Task: a.Task, Scopes: a.Scopes, TTL: a.TTL.Duration, IssuedBy: "writ-lab",
		})
		if err != nil {
			return nil, fmt.Errorf("agent %s: %w", a.Name, err)
		}
		sb.agents[a.Name] = agentToken{token: tok, id: rec.ID}
	}

	readyCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := sb.stack.Gateway.WaitReady(readyCtx); err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp", sb.stack.Gateway.HTTPHandler(sb.stack.Issuer))
	if sb.URL, err = sb.serve(mux); err != nil {
		return nil, err
	}
	sb.URL += "/mcp"
	return sb, nil
}

func (sb *Sandbox) startUpstream(kind string) (upstream.Upstream, error) {
	switch kind {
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
		return &upstream.HTTP{ID: "fake", Endpoint: base + "/mcp"}, nil
	}
	return nil, fmt.Errorf("unknown upstream kind %q", kind)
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
	data, err := PolicyData(setup.Policy)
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
	return json.MarshalIndent(merge(base, spec.Data), "", "  ")
}

// merge returns base with over merged in: objects merge key by key,
// anything else (including arrays) replaces. A null removes the key.
func merge(base, over map[string]any) map[string]any {
	out := make(map[string]any, len(base))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range over {
		if v == nil {
			delete(out, k)
			continue
		}
		if ov, ok := v.(map[string]any); ok {
			if bv, ok := out[k].(map[string]any); ok {
				out[k] = merge(bv, ov)
				continue
			}
		}
		out[k] = v
	}
	return out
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
