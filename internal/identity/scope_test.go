package identity_test

import (
	"strings"
	"testing"

	"github.com/brian-schoonmaker/writ/internal/identity"
)

func TestParseScope(t *testing.T) {
	for s, want := range map[string]identity.Scope{
		"*":                         {Upstream: "*", Class: "*"},
		"render:read":               {Upstream: "render", Class: "read"},
		"render:*@staging":          {Upstream: "render", Class: "*", Environment: "staging"},
		"render/list_logs":          {Upstream: "render", Tool: "list_logs"},
		"render/list_logs@evm-1.a":  {Upstream: "render", Tool: "list_logs", Environment: "evm-1.a"},
		"files/read":                {Upstream: "files", Tool: "read"}, // a tool may be called what a class is
		"tickets/issues/list.all-1": {Upstream: "tickets", Tool: "issues/list.all-1"},
	} {
		got, err := identity.ParseScope(s)
		if err != nil || got != want {
			t.Errorf("%s: %+v, %v", s, got, err)
		}
		if got.String() != s {
			t.Errorf("%s: written back as %s", s, got)
		}
	}
	for _, s := range []string{
		"", "render", "render:", "render/", "render:admin", "/list_logs", ":read", "*:read", "*@staging", "*/list_logs",
		"render:read@", "render:read@a@b", "render:read@a b", "render/a b", "render/a,b", "render/a:b", "Render:read",
		"render:read\n", "render/" + strings.Repeat("a", 129),
	} {
		if got, err := identity.ParseScope(s); err == nil {
			t.Errorf("%q: read as %+v", s, got)
		}
	}
}

func TestCovers(t *testing.T) {
	tests := []struct {
		granted string
		req     string
		want    bool
	}{
		{"render:destructive", "render:read", true},
		{"render:destructive", "render:write", true},
		{"render:write", "render:destructive", false},
		{"render:read", "render:read", true},
		{"render:*", "render:destructive", true},
		{"*", "files:write", true},
		{"render:destructive", "files:read", false},
		{"render:destructive", "*", false},
		{"render:destructive", "render:admin", false},
		{"*", "render:unknown", false},
		{"*", "*", true},

		{"render/list_logs", "render/list_logs", true},
		{"render/list_logs", "render/get_metrics", false},
		{"render/list_logs", "files/list_logs", false},
		{"render/list_logs", "render:read", false},
		{"render:destructive", "render/list_logs", true},
		{"*", "render/list_logs@staging", true},
		// The tool may be more than a read.
		{"render:read", "render/list_logs", false},

		{"render:read", "render:read@staging", true},
		{"render:read@staging", "render:read@staging", true},
		{"render:read@staging", "render:read@production", false},
		{"render:read@staging", "render:read", false},
		{"render/list_logs", "render/list_logs@staging", true},
		{"render/list_logs@staging", "render/list_logs", false},
		{"render:*@staging", "render:*", false},
	}
	for _, tc := range tests {
		if got := identity.Covers([]string{"files:read@elsewhere", tc.granted}, tc.req); got != tc.want {
			t.Errorf("Covers(%s, %s) = %v, want %v", tc.granted, tc.req, got, tc.want)
		}
	}
}
