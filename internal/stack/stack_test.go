package stack_test

import (
	"bytes"
	"context"
	"io/fs"
	"log/slog"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/brian-schoonmaker/writ/internal/policy"
	"github.com/brian-schoonmaker/writ/internal/stack"
	"github.com/brian-schoonmaker/writ/internal/upstream"
	"github.com/brian-schoonmaker/writ/policies"
)

// A gateway that will refuse every call says why when it starts.
func TestSaysWhenThePolicyDoesNotListTheUpstream(t *testing.T) {
	open := func(ctx context.Context, fsys fs.FS) (*policy.OPA, error) {
		opa, _, err := policy.NewOPAFromFS(ctx, fsys, "test")
		return opa, err
	}
	writs := func(ctx context.Context) (*policy.OPA, error) {
		return open(ctx, policies.FS)
	}
	own := func(ctx context.Context) (*policy.OPA, error) {
		return open(ctx, fstest.MapFS{"writ/authz.rego": {Data: []byte("package writ.authz\n\ndecision := {\"allow\": true, \"reasons\": []}\n")}})
	}
	for name, tc := range map[string]struct {
		upstream string
		policy   func(context.Context) (*policy.OPA, error)
		warns    bool
	}{
		"listed":              {"render", writs, false},
		"not listed":          {"render-prod", writs, true},
		"a policy of its own": {"render-prod", own, false},
	} {
		t.Run(name, func(t *testing.T) {
			var logged bytes.Buffer
			s, err := stack.Open(t.Context(), stack.Config{
				Upstream: &upstream.HTTP{ID: tc.upstream, Endpoint: "http://127.0.0.1:1"},
				Policy:   tc.policy,
				Log:      slog.New(slog.NewTextHandler(&logged, nil)),
			})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = s.Close() }()
			if got := strings.Contains(logged.String(), "missing=upstreams.render-prod"); got != tc.warns {
				t.Errorf("said so: %v\n%s", got, &logged)
			}
			if strings.Contains(logged.String(), "could not tell") {
				t.Errorf("%s", &logged)
			}
		})
	}
}
