package lab_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brian-schoonmaker/writ/internal/lab"
)

const handWritten = `# Who may deploy.
apiVersion: writ.dev/v1alpha1
kind: Setup
name: mine

upstream: {kind: render-sim}
policy:
  data:
    upstreams:
      render:
        protected_action: approve # ask bob
        approval_timeout_seconds: 60
agents:
  # Reads only.
  - name: reader
    scopes: ["render:read"]
  # Ships.
  - name: deployer
    scopes: [render:destructive]
    ttl: 5m
approvals:
  timeout: 2m
`

func workspace(t *testing.T, files map[string]string) *lab.Workspace {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return &lab.Workspace{Dir: dir}
}

func read(t *testing.T, ws *lab.Workspace, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(ws.Dir, rel)) //nolint:gosec // a test's own directory
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func scenarioText(name, setup string) string {
	return "# Why this matters.\napiVersion: writ.dev/v1alpha1\nkind: Scenario\nname: " + name + "\nsetup: " + setup + " # shared\n\nsteps:\n  - call: {agent: reader, tool: list_services}\n"
}

// Saving from a form changes what changed, and keeps how the rest is written.
func TestSavingKeepsTheRestOfTheFile(t *testing.T) {
	ws := workspace(t, map[string]string{"setups/mine.yaml": handWritten})
	f, err := ws.Setup("mine")
	if err != nil {
		t.Fatal(err)
	}
	save := func() string {
		t.Helper()
		if _, _, err := ws.SaveSetup(f.Setup, nil, lab.Replace); err != nil {
			t.Fatal(err)
		}
		return read(t, ws, "setups/mine.yaml")
	}
	if got := save(); got != handWritten {
		t.Errorf("nothing changed, but the file did:\n%s", got)
	}

	f.Setup.Description = "Deploys"
	f.Setup.Agents = append([]lab.AgentSpec{{Name: "new", Scopes: []string{"render:read"}}}, f.Setup.Agents...)
	f.Setup.Agents[2].Task = "ship v2"
	f.Setup.Policy.Data["upstreams"].(map[string]any)["render"].(map[string]any)["protected_action"] = "deny"
	got := save()
	for _, want := range []string{
		"# Who may deploy.\napiVersion", "name: mine\ndescription: Deploys\n", "upstream: {kind: render-sim}",
		"protected_action: deny # ask bob\n        approval_timeout_seconds: 60",
		`scopes: ["render:read"]`, "# Ships.", "timeout: 2m\n", "task: ship v2",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	back, err := ws.Setup("mine")
	if err != nil || len(back.Setup.Agents) != 3 || back.Setup.Agents[2].Task != "ship v2" {
		t.Errorf("read back: %+v %v", back.Setup, err)
	}

	// Removing one of a list leaves the others' comments with them.
	f.Setup.Agents = f.Setup.Agents[2:]
	if got := save(); !strings.Contains(got, "# Ships.\n  - name: deployer") || strings.Contains(got, "reader") {
		t.Errorf("after removing agents:\n%s", got)
	}
}

// A value shared through an anchor can't change in one place only.
func TestSavingAnAnchorSaysTheRightThing(t *testing.T) {
	text := strings.Replace(strings.Replace(handWritten, `["render:read"]`, "&s [render:read]", 1), "scopes: [render:destructive]", "scopes: *s", 1)
	ws := workspace(t, map[string]string{"setups/mine.yaml": text})
	f, err := ws.Setup("mine")
	if err != nil {
		t.Fatal(err)
	}
	f.Setup.Agents[0].Scopes = []string{"render:write"}
	if _, _, err := ws.SaveSetup(f.Setup, nil, lab.Replace); err != nil {
		t.Fatal(err)
	}
	back, err := ws.Setup("mine")
	if err != nil || back.Setup.Agents[0].Scopes[0] != "render:write" || back.Setup.Agents[1].Scopes[0] != "render:read" {
		t.Errorf("read back: %+v %v", back.Setup, err)
	}
}

func TestSavingTextKeepsItAsItIs(t *testing.T) {
	ws := workspace(t, map[string]string{"setups/mine.yaml": handWritten})
	text := scenarioText("typed", "mine")
	sc, err := lab.ParseScenario([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ws.SaveScenario(sc, []byte(text), lab.CreateOnly); err != nil {
		t.Fatal(err)
	}
	// Files name their setup by path; the rest is as typed.
	if got := read(t, ws, "typed.yaml"); got != scenarioText("typed", "setups/mine.yaml") {
		t.Errorf("saved:\n%s", got)
	}
}

func TestRename(t *testing.T) {
	broken := strings.Replace(scenarioText("broken", "setups/mine.yaml"), "tool:", "tooool:", 1)
	ws := workspace(t, map[string]string{
		"setups/mine.yaml":  handWritten,
		"setups/other.yaml": strings.Replace(handWritten, "name: mine", "name: elsewhere", 1),
		"01-first.yaml":     scenarioText("first", "setups/mine.yaml"),
		"broken.yaml":       broken,
		"second.yaml":       scenarioText("second", "setups/other.yaml"),
	})
	f, err := ws.RenameSetup("mine", "ours")
	if err != nil || f.File != "setups/ours.yaml" {
		t.Fatalf("rename: %+v %v", f, err)
	}
	if got := read(t, ws, "setups/ours.yaml"); got != strings.Replace(handWritten, "name: mine", "name: ours", 1) {
		t.Errorf("renamed file:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(ws.Dir, "setups/mine.yaml")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the old file is still there: %v", err)
	}
	if got := read(t, ws, "01-first.yaml"); got != scenarioText("first", "setups/ours.yaml") {
		t.Errorf("a scenario that uses it:\n%s", got)
	}
	if got := read(t, ws, "broken.yaml"); !strings.Contains(got, "setup: setups/ours.yaml # shared") {
		t.Errorf("a broken scenario that uses it:\n%s", got)
	}
	if got := read(t, ws, "second.yaml"); got != scenarioText("second", "setups/other.yaml") {
		t.Errorf("a scenario that doesn't:\n%s", got)
	}

	// A file not named after what's in it stays put.
	if sc, err := ws.RenameScenario("first", "opening"); err != nil || sc.File != "01-first.yaml" || sc.Scenario.Name != "opening" {
		t.Errorf("rename a scenario: %+v %v", sc, err)
	}
	if sc, err := ws.RenameScenario("second", "true"); err != nil || sc.File != "true.yaml" {
		t.Errorf("a name YAML would read as something else: %+v %v", sc, err)
	}

	for _, c := range []struct {
		name, to string
		want     error
	}{{"ours", "elsewhere", lab.ErrConflict}, {"ours", "other", lab.ErrConflict}, {"ours", "../x", lab.ErrBadName}, {"nope", "x", lab.ErrNotFound}} {
		if _, err := ws.RenameSetup(c.name, c.to); !errors.Is(err, c.want) {
			t.Errorf("%s to %s: %v, want %v", c.name, c.to, err, c.want)
		}
	}
	if got := read(t, ws, "setups/other.yaml"); !strings.Contains(got, "name: elsewhere") {
		t.Errorf("a refused rename wrote over a file:\n%s", got)
	}
}

func TestBrokenFilesCanBeFixed(t *testing.T) {
	servers := "servers:\n  - name: x\n    command: [secret-tool]\n"
	ws := workspace(t, map[string]string{
		"setups/mine.yaml":    handWritten,
		"setups/bad.yaml":     "kind: Setup\nname: [\n",
		"bad.yaml":            "kind: Scenario\nname: 'x\n",
		"servers.yaml":        servers,
		"broken-servers.yaml": servers + "  - [\n",
	})
	// A file that isn't even YAML is listed, not left out.
	if _, bad, err := ws.Setups(); err != nil || len(bad) != 1 || bad[0].File != "setups/bad.yaml" {
		t.Errorf("setups: %+v %v", bad, err)
	}
	if _, bad, err := ws.Scenarios(); err != nil || len(bad) != 1 || bad[0].File != "bad.yaml" {
		t.Errorf("scenarios: %+v %v", bad, err)
	}
	// Servers files hold commands, and nothing outside the workspace is its business.
	for _, rel := range []string{"servers.yaml", "broken-servers.yaml", "../x.yaml", "/etc/hosts", "", "setups/../setups/bad.yaml"} {
		if f, err := ws.Text(rel); !errors.Is(err, lab.ErrNotFound) {
			t.Errorf("%q: %+v %v", rel, f, err)
		}
	}

	if _, err := ws.SaveText("setups/bad.yaml", []byte("kind: Setup\n")); err == nil {
		t.Error("saved a setup that doesn't load")
	}
	if _, err := ws.SaveText("setups/bad.yaml", []byte(handWritten)); !errors.Is(err, lab.ErrConflict) {
		t.Errorf("a name that's taken: %v", err)
	}
	if _, err := ws.SaveText("bad.yaml", []byte(handWritten)); err == nil {
		t.Error("saved a setup as a scenario")
	}
	if _, err := ws.SaveText("bad.yaml", []byte(scenarioText("fixed", "nope"))); err == nil {
		t.Error("saved a scenario without its setup")
	}
	if f, err := ws.SaveText("bad.yaml", []byte(scenarioText("fixed", "mine"))); err != nil || f.Name != "fixed" || f.YAML != scenarioText("fixed", "setups/mine.yaml") {
		t.Errorf("fixed: %+v %v", f, err)
	}
}

// A comment stays with the item it's about, when the list around it changes.
func TestCommentsFollowTheirItems(t *testing.T) {
	type item map[string]any
	for name, c := range map[string]struct {
		file string
		want []item
		out  string
	}{
		"an unnamed one is removed, and the last changed": {
			"steps:\n  # one\n  - wait: 1s\n  # two\n  - wait: 2s\n  # three\n  - wait: 3s\n",
			[]item{{"wait": "2s"}, {"wait": "4s"}},
			"steps:\n  # two\n  - wait: 2s\n  # three\n  - wait: 4s\n",
		},
		"named ones swap, and both change": {
			"steps:\n  # a\n  - name: a\n    n: 1\n  # b\n  - name: b\n    n: 1\n",
			[]item{{"name": "b", "n": 2}, {"name": "a", "n": 2}},
			"steps:\n  # b\n  - name: b\n    n: 2\n  # a\n  - name: a\n    n: 2\n",
		},
		"an alias moves ahead of its anchor": {
			"steps:\n  - name: a\n    v: &v [x]\n  - name: b\n    v: *v\n",
			[]item{{"name": "b", "v": []string{"x"}}, {"name": "a", "v": []string{"x"}}},
			"steps:\n  - name: b\n    v: [x]\n  - name: a\n    v: [x]\n",
		},
	} {
		got, err := lab.UpdateYAML([]byte(c.file), map[string]any{"steps": c.want})
		if err != nil || string(got) != c.out {
			t.Errorf("%s: %v\n%s\nwant\n%s", name, err, got, c.out)
		}
	}
}
