package stack_test

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/fakeupstream"
	"github.com/brian-schoonmaker/writ/internal/identity"
	"github.com/brian-schoonmaker/writ/internal/policy"
	"github.com/brian-schoonmaker/writ/internal/stack"
	"github.com/brian-schoonmaker/writ/internal/upstream"
)

type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

// BenchmarkCall is one tool call over HTTP, straight to a server and through
// a gateway that checks a token, evaluates policy, and records it. The server
// does almost nothing, so the difference is what Writ adds:
//
//	go test ./internal/stack -run '^$' -bench Call
func BenchmarkCall(b *testing.B) {
	fake := fakeupstream.NewServer(fakeupstream.NewStore())
	direct := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return fake }, nil))
	b.Cleanup(func() { direct.CloseClientConnections(); direct.Close() })

	dir := b.TempDir()
	bundle, _, err := policy.BuildBundle("../../policies", "")
	if err != nil {
		b.Fatal(err)
	}
	path := filepath.Join(dir, "policy.tar.gz")
	if err := os.WriteFile(path, bundle, 0o600); err != nil {
		b.Fatal(err)
	}
	st, err := stack.Open(b.Context(), stack.Config{
		Upstream: &upstream.HTTP{ID: "fake", Endpoint: direct.URL}, AuditDB: filepath.Join(dir, "audit.db"), IdentityDir: dir,
		Log: slog.New(slog.DiscardHandler),
		Policy: func(ctx context.Context) (*policy.OPA, error) {
			return policy.NewOPA(ctx, []byte("bundles: {writ: {resource: 'file://"+path+"'}}"), "bench")
		},
	})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = st.Close() })
	if err := st.Gateway.WaitReady(b.Context()); err != nil {
		b.Fatal(err)
	}
	token, _, err := st.Issuer.Issue(b.Context(), identity.Grant{Agent: "bench", Scopes: []string{"fake:read"}, TTL: time.Hour})
	if err != nil {
		b.Fatal(err)
	}
	gw := httptest.NewServer(st.Gateway.HTTPHandler(st.Issuer))
	b.Cleanup(func() { gw.CloseClientConnections(); gw.Close() })

	for name, url := range map[string]string{"direct": direct.URL, "writ": gw.URL} {
		connect := func(b *testing.B) *mcp.ClientSession {
			cs, err := mcp.NewClient(&mcp.Implementation{Name: "bench"}, nil).Connect(b.Context(), &mcp.StreamableClientTransport{Endpoint: url, HTTPClient: &http.Client{Transport: bearer(token)}}, nil)
			if err != nil {
				b.Fatal(err)
			}
			return cs
		}
		call := func(b *testing.B, cs *mcp.ClientSession) {
			res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "get_item", Arguments: map[string]any{"id": "item-1"}})
			if err != nil || res.IsError {
				b.Errorf("%+v %v", res, err)
			}
		}
		b.Run(name, func(b *testing.B) {
			cs := connect(b)
			defer func() { _ = cs.Close() }()
			for b.Loop() {
				call(b, cs)
			}
		})
		b.Run(name+"-parallel", func(b *testing.B) {
			b.RunParallel(func(pb *testing.PB) {
				cs := connect(b)
				defer func() { _ = cs.Close() }()
				for pb.Next() {
					call(b, cs)
				}
			})
		})
	}
}
