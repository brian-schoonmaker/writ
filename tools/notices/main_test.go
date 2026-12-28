package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write1(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestNotices(t *testing.T) {
	web := t.TempDir()
	write1(t, filepath.Join(web, "package-lock.json"), `{"packages": {
		"": {"version": "0.0.0"},
		"node_modules/@scope/shown": {"version": "1.2.3"},
		"node_modules/a/node_modules/nested": {"version": "4.5.6"},
		"node_modules/only-for-tests": {"version": "7.8.9", "dev": true}}}`)
	write1(t, filepath.Join(web, "node_modules/@scope/shown/LICENSE.md"), "shown's license")
	write1(t, filepath.Join(web, "node_modules/a/node_modules/nested/license"), "nested's license")

	var out strings.Builder
	if err := run(&out, web, []string{"linux/amd64"}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"\n@scope/shown 1.2.3\n", "shown's license", "\nnested 4.5.6\n", "nested's license",
		"\nGo go1.", "\ngithub.com/open-policy-agent/opa v", "\nmodernc.org/sqlite v",
		"Mozilla Public License", // its terms ask for the source's address, which each entry has
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q", want)
		}
	}
	for _, not := range []string{"only-for-tests", "\ngithub.com/brian-schoonmaker/writ "} {
		if strings.Contains(out.String(), not) {
			t.Errorf("has %q", not)
		}
	}

	if err := os.Remove(filepath.Join(web, "node_modules/@scope/shown/LICENSE.md")); err != nil {
		t.Fatal(err)
	}
	if err := run(&out, web, nil); err == nil || !strings.Contains(err.Error(), "@scope/shown 1.2.3 has no license file") {
		t.Errorf("a missing license: %v", err)
	}
}
