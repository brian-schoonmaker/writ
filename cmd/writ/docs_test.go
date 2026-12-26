package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// The guide to running a gateway covers every flag writ serve has, and names
// none it doesn't.
func TestOperationsGuideCoversServeFlags(t *testing.T) {
	b, err := os.ReadFile("../../docs/operations.md")
	if err != nil {
		t.Fatal(err)
	}
	guide := string(b)
	flags := regexp.MustCompile(`(?m)^  -([a-z0-9-]+)`).FindAllStringSubmatch(writ(t, t.TempDir(), nil, "serve", "-h").stderr, -1)
	if len(flags) < 30 {
		t.Fatalf("only %d flags found", len(flags))
	}
	known := map[string]bool{}
	for _, f := range flags {
		known[f[1]] = true
		if !regexp.MustCompile("`-" + f[1] + "[ `]").MatchString(guide) {
			t.Errorf("docs/operations.md doesn't cover -%s", f[1])
		}
	}
	for _, m := range regexp.MustCompile("`-([a-z0-9-]+)[ `]").FindAllStringSubmatch(guide, -1) {
		if prefix, _, _ := strings.Cut(m[1], "-"); !known[m[1]] && (prefix == "upstream" || prefix == "approval" || prefix == "approvals" || prefix == "oidc" || prefix == "otel" || prefix == "k8s") {
			t.Errorf("docs/operations.md names -%s, which writ serve doesn't have", m[1])
		}
	}
}
