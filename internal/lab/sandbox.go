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
	"testing/fstest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/approval"
	"github.com/brian-schoonmaker/writ/internal/audit"
	"github.com/brian-schoonmaker/writ/internal/fakeupstream"
	"github.com/brian-schoonmaker/writ/internal/gateway"
	"github.com/brian-schoonmaker/writ/internal/identity"
	"github.com/brian-schoonmaker/writ/internal/policy"
	"github.com/brian-schoonmaker/writ/internal/render"
	"github.com/brian-schoonmaker/writ/internal/rendersim"
	"github.com/brian-schoonmaker/writ/internal/telemetry"
	"github.com/brian-schoonmaker/writ/internal/upstream"
	"github.com/brian-schoonmaker/writ/policies"
)

// Sandbox is a running gateway built from a Setup, with its own temporary
// directory, upstream, policy, tokens, approvals, and audit log.
type Sandbox struct {
	Setup *Setup
	// URL is the gateway's MCP endpoint (on 127.0.0.1).
	URL string

	dir       string
	gw        *gateway.Gateway
	opa       *policy.OPA
	audit     *audit.SQLite
	auditPath string
	issuer    *identity.Issuer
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

	sb.gw = gateway.New(up, log)
	if setup.Upstream.Kind == UpstreamRenderSim {
		sb.gw.SetProfile(render.Profile())
		sb.gw.SetResolver(render.NewResolver(30 * time.Second))
	}

	// The audit log, signed and hash-chained, as in writ serve.
	sb.auditPath = filepath.Join(dir, "audit.db")
	if sb.audit, err = audit.Open(sb.auditPath); err != nil {
		return nil, err
	}
	key, err := identity.LoadOrCreateKey(filepath.Join(dir, "audit-signing.key"))
	if err != nil {
		return nil, err
	}
	sb.audit.SetSigningKey(key)
	sb.gw.EnableAudit(sb.audit)
	sb.gw.Server().AddReceivingMiddleware(telemetry.Middleware(up.Name()))

	if sb.opa, sb.revision, err = startPolicy(ctx, dir, setup.Policy, setup.Name); err != nil {
		return nil, fmt.Errorf("policy: %w", err)
	}
	sb.gw.EnablePolicy(sb.opa)

	timeout, maxTimeout := 2*time.Minute, time.Hour
	if d := setup.Approvals.Timeout.Duration; d > 0 {
		timeout = d
	}
	if d := setup.Approvals.MaxTimeout.Duration; d > 0 {
		maxTimeout = d
	}
	sb.approvals = approval.NewStore()
	sb.gw.EnableApprovals(sb.approvals, timeout, maxTimeout)

	if sb.issuer, err = identity.Open(filepath.Join(dir, "signing.key"), filepath.Join(dir, "tokens.db"), "writ:"+up.Name()); err != nil {
		return nil, err
	}
	for _, a := range setup.Agents {
		tok, rec, err := sb.issuer.Issue(ctx, identity.Grant{
			Agent: a.Name, OnBehalfOf: a.OnBehalfOf, Task: a.Task, Scopes: a.Scopes, TTL: a.TTL.Duration, IssuedBy: "writ-lab",
		})
		if err != nil {
			return nil, fmt.Errorf("agent %s: %w", a.Name, err)
		}
		sb.agents[a.Name] = agentToken{token: tok, id: rec.ID}
	}

	readyCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := sb.gw.WaitReady(readyCtx); err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp", sb.gw.HTTPHandler(sb.issuer))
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

// startPolicy builds a bundle from Writ's embedded Rego and the default
// settings with spec.Data merged in, and starts embedded OPA on it.
func startPolicy(ctx context.Context, dir string, spec PolicySpec, name string) (*policy.OPA, string, error) {
	data, err := PolicyData(spec)
	if err != nil {
		return nil, "", err
	}
	overlay := fstest.MapFS{"writ/data.json": &fstest.MapFile{Data: data}}
	err = fs.WalkDir(policies.FS, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path == "writ/data.json" {
			return err
		}
		b, err := fs.ReadFile(policies.FS, path)
		if err != nil {
			return err
		}
		overlay[path] = &fstest.MapFile{Data: b}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	tarball, revision, err := policy.BuildBundleFS(overlay)
	if err != nil {
		return nil, "", err
	}
	path := filepath.Join(dir, "bundle.tar.gz")
	if err := os.WriteFile(path, tarball, 0o600); err != nil {
		return nil, "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	o, err := policy.NewOPA(ctx, []byte("bundles:\n  writ:\n    resource: file://"+path+"\n"), "writ-lab-"+name)
	return o, revision, err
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
	if sb.gw != nil {
		_ = sb.gw.Close()
	}
	if sb.opa != nil {
		sb.opa.Close(ctx)
	}
	if sb.issuer != nil {
		_ = sb.issuer.Close()
	}
	if sb.audit != nil {
		_ = sb.audit.Close()
	}
	_ = os.RemoveAll(sb.dir)
}

// PolicyRevision is the revision of the sandbox's policy bundle.
func (sb *Sandbox) PolicyRevision() string { return sb.revision }

// Audit is the sandbox's audit log.
func (sb *Sandbox) Audit() *audit.SQLite { return sb.audit }

// Approvals is the sandbox's approval queue.
func (sb *Sandbox) Approvals() *approval.Store { return sb.approvals }

// errUnknownAgent is returned for a call as an agent the setup doesn't declare.
var errUnknownAgent = errors.New("not an agent in the setup")

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
