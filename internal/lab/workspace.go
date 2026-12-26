package lab

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	yamlv3 "go.yaml.in/yaml/v3"
)

// Workspace is a directory of scenarios with their setups in setups/, as in
// the repository's scenarios/. The lab API reads and writes it; files stay
// the source of truth, so anything made in the console can be reviewed,
// committed, and run with `writ scenario run`.
//
// Names are the files' name fields (lowercase, digits, dashes), so they
// never contain path separators. New files are written as <name>.yaml;
// existing files keep their paths (e.g. 01-scoped-tokens.yaml).
type Workspace struct {
	Dir string
	mu  sync.Mutex // serializes writes
}

// Errors from Workspace.
var (
	ErrNotFound = errors.New("not found")
	ErrInUse    = errors.New("in use")
	ErrConflict = errors.New("nothing was saved")
)

// SetupFile is a setup and where it lives.
type SetupFile struct {
	File  string `json:"file"` // relative to the workspace
	Setup *Setup `json:"setup"`
}

// ScenarioFile is a scenario and where it lives. SetupName is the name of
// the setup it uses ("" if its setup file is missing or invalid).
type ScenarioFile struct {
	File      string    `json:"file"`
	SetupName string    `json:"setupName"`
	Scenario  *Scenario `json:"scenario"`
}

// Invalid is a file in the workspace that doesn't parse or validate.
type Invalid struct {
	File  string `json:"file"`
	Error string `json:"error"`
}

func (w *Workspace) setupsDir() string { return filepath.Join(w.Dir, "setups") }

// Setups lists every setup, by name, and files that fail to load.
func (w *Workspace) Setups() ([]SetupFile, []Invalid, error) {
	var out []SetupFile
	var bad []Invalid
	err := w.each(w.setupsDir(), func(rel string, b []byte) {
		if k, _ := Kind(b); k != KindSetup {
			return
		}
		s, err := ParseSetup(b)
		if err != nil {
			bad = append(bad, Invalid{File: rel, Error: err.Error()})
			return
		}
		out = append(out, SetupFile{File: rel, Setup: s})
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Setup.Name < out[j].Setup.Name })
	return out, bad, err
}

// Scenarios lists every scenario, by file, and files that fail to load.
func (w *Workspace) Scenarios() ([]ScenarioFile, []Invalid, error) {
	setups, _, err := w.Setups()
	if err != nil {
		return nil, nil, err
	}
	byFile := map[string]string{}
	for _, s := range setups {
		byFile[s.File] = s.Setup.Name
	}
	var out []ScenarioFile
	var bad []Invalid
	err = w.each(w.Dir, func(rel string, b []byte) {
		if strings.HasPrefix(rel, "setups/") {
			return
		}
		if k, _ := Kind(b); k != KindScenario {
			return
		}
		s, err := ParseScenario(b)
		if err != nil {
			bad = append(bad, Invalid{File: rel, Error: err.Error()})
			return
		}
		out = append(out, ScenarioFile{File: rel, SetupName: byFile[filepath.ToSlash(filepath.Clean(s.Setup))], Scenario: s})
	})
	sort.Slice(out, func(i, j int) bool { return out[i].File < out[j].File })
	return out, bad, err
}

// each calls fn for every YAML file under dir, with its path relative to
// the workspace.
func (w *Workspace) each(dir string, fn func(rel string, b []byte)) error {
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) && path == dir {
				return filepath.SkipDir
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		if ext := strings.ToLower(filepath.Ext(path)); ext != ".yaml" && ext != ".yml" {
			return nil
		}
		b, err := os.ReadFile(path) //nolint:gosec // inside the workspace
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(w.Dir, path)
		fn(filepath.ToSlash(rel), b)
		return nil
	})
	return err
}

// Setup returns the setup named name.
func (w *Workspace) Setup(name string) (SetupFile, error) {
	all, _, err := w.Setups()
	if err != nil {
		return SetupFile{}, err
	}
	for _, s := range all {
		if s.Setup.Name == name {
			return s, nil
		}
	}
	return SetupFile{}, fmt.Errorf("setup %q: %w", name, ErrNotFound)
}

// Scenario returns the scenario named name, and its setup.
func (w *Workspace) Scenario(name string) (ScenarioFile, *Setup, error) {
	all, _, err := w.Scenarios()
	if err != nil {
		return ScenarioFile{}, nil, err
	}
	for _, s := range all {
		if s.Scenario.Name != name {
			continue
		}
		if s.SetupName == "" {
			return s, nil, fmt.Errorf("scenario %q: its setup %q is missing or invalid", name, s.Scenario.Setup)
		}
		st, err := w.Setup(s.SetupName)
		return s, st.Setup, err
	}
	return ScenarioFile{}, nil, fmt.Errorf("scenario %q: %w", name, ErrNotFound)
}

// SaveMode says what saving may do to a file that's already there.
type SaveMode int

// Save modes.
const (
	// Replace overwrites the item with the same name, or creates it.
	Replace SaveMode = iota
	// CreateOnly refuses (ErrConflict) if the name or its file is taken.
	CreateOnly
)

// SaveSetup writes s, replacing the file of the setup with the same name
// (or creating setups/<name>.yaml). It reports whether it created one.
func (w *Workspace) SaveSetup(s *Setup, mode SaveMode) (SetupFile, bool, error) {
	if err := s.Validate(); err != nil {
		return SetupFile{}, false, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	rel := "setups/" + s.Name + ".yaml"
	created := true
	if cur, err := w.Setup(s.Name); err == nil {
		rel, created = cur.File, false
	} else if !errors.Is(err, ErrNotFound) {
		return SetupFile{}, false, err
	}
	if err := w.free("setup", s.Name, rel, created, mode); err != nil {
		return SetupFile{}, false, err
	}
	if err := w.write(rel, s); err != nil {
		return SetupFile{}, false, err
	}
	return SetupFile{File: rel, Setup: s}, created, nil
}

// free checks that saving to rel keeps to mode. A new item's file can exist
// without the item: it may not load, or hold something under another name.
// Writing over that would lose it, so no mode allows it.
func (w *Workspace) free(kind, name, rel string, created bool, mode SaveMode) error {
	if !created {
		if mode == CreateOnly {
			return fmt.Errorf("a %s named %q already exists (%s): %w", kind, name, rel, ErrConflict)
		}
		return nil
	}
	if _, err := os.Stat(filepath.Join(w.Dir, filepath.FromSlash(rel))); err == nil {
		return fmt.Errorf("%s already exists but isn't a %s named %q that loads; fix or rename that file: %w", rel, kind, name, ErrConflict)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// SaveScenario writes s. Its setup may be given by name; it's stored as the
// setup's file path, as scenario files expect.
func (w *Workspace) SaveScenario(s *Scenario, mode SaveMode) (ScenarioFile, bool, error) {
	if err := s.Validate(); err != nil {
		return ScenarioFile{}, false, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	setupName, setupFile, err := w.resolveSetup(s.Setup)
	if err != nil {
		return ScenarioFile{}, false, err
	}
	setup, err := w.Setup(setupName)
	if err != nil {
		return ScenarioFile{}, false, err
	}
	if err := s.CheckAgents(setup.Setup); err != nil {
		return ScenarioFile{}, false, err
	}
	s.Setup = setupFile
	rel := s.Name + ".yaml"
	created := true
	if cur, _, err := w.Scenario(s.Name); err == nil || (cur.Scenario != nil && cur.Scenario.Name == s.Name) {
		rel, created = cur.File, false
	} else if !errors.Is(err, ErrNotFound) {
		return ScenarioFile{}, false, err
	}
	if err := w.free("scenario", s.Name, rel, created, mode); err != nil {
		return ScenarioFile{}, false, err
	}
	if err := w.write(rel, s); err != nil {
		return ScenarioFile{}, false, err
	}
	return ScenarioFile{File: rel, SetupName: setupName, Scenario: s}, created, nil
}

// resolveSetup accepts a setup name or a setup file path and returns both.
func (w *Workspace) resolveSetup(ref string) (name, file string, err error) {
	all, _, err := w.Setups()
	if err != nil {
		return "", "", err
	}
	clean := filepath.ToSlash(filepath.Clean(ref))
	for _, s := range all {
		if s.Setup.Name == ref || s.File == clean {
			return s.Setup.Name, s.File, nil
		}
	}
	return "", "", fmt.Errorf("setup %q: %w", ref, ErrNotFound)
}

// ResolveSetup returns the setup a scenario names (by name or file).
func (w *Workspace) ResolveSetup(ref string) (*Setup, error) {
	name, _, err := w.resolveSetup(ref)
	if err != nil {
		return nil, err
	}
	s, err := w.Setup(name)
	return s.Setup, err
}

// DeleteSetup removes a setup no scenario uses.
func (w *Workspace) DeleteSetup(name string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	cur, err := w.Setup(name)
	if err != nil {
		return err
	}
	scs, _, err := w.Scenarios()
	if err != nil {
		return err
	}
	var users []string
	for _, s := range scs {
		if s.SetupName == name {
			users = append(users, s.Scenario.Name)
		}
	}
	if len(users) > 0 {
		return fmt.Errorf("setup %q is used by %s: %w", name, strings.Join(users, ", "), ErrInUse)
	}
	return os.Remove(filepath.Join(w.Dir, filepath.FromSlash(cur.File)))
}

// DeleteScenario removes a scenario.
func (w *Workspace) DeleteScenario(name string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	cur, _, err := w.Scenario(name)
	if cur.Scenario == nil {
		return err
	}
	return os.Remove(filepath.Join(w.Dir, filepath.FromSlash(cur.File)))
}

// write saves v as YAML at rel, atomically, keeping field order.
func (w *Workspace) write(rel string, v any) error {
	b, err := MarshalYAML(v)
	if err != nil {
		return err
	}
	path := filepath.Join(w.Dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil { //nolint:gosec // a shared, reviewable directory
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".writ-lab-*.yaml")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// MarshalYAML encodes v as YAML in its JSON field order (apiVersion, kind,
// name, … rather than alphabetical), so saved files read like hand-written
// ones.
func MarshalYAML(v any) ([]byte, error) {
	j, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var node yamlv3.Node
	if err := yamlv3.Unmarshal(j, &node); err != nil { // JSON is YAML; order is kept
		return nil, err
	}
	flowToBlock(&node)
	var buf bytes.Buffer
	enc := yamlv3.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&node); err != nil {
		return nil, err
	}
	return buf.Bytes(), enc.Close()
}

// flowToBlock turns JSON's flow style into YAML's block style, keeping
// short scalar lists (like scopes) on one line, and double-quoted strings
// plain where YAML allows.
func flowToBlock(n *yamlv3.Node) {
	n.Style &^= yamlv3.FlowStyle
	if n.Kind == yamlv3.ScalarNode && n.Style&yamlv3.DoubleQuotedStyle != 0 {
		n.Style &^= yamlv3.DoubleQuotedStyle // the encoder re-quotes when needed
	}
	if n.Kind == yamlv3.SequenceNode {
		simple := len(n.Content) > 0 && len(n.Content) <= 6
		for _, c := range n.Content {
			if c.Kind != yamlv3.ScalarNode || len(c.Value) > 40 {
				simple = false
			}
		}
		if simple {
			for _, c := range n.Content {
				flowToBlock(c)
			}
			n.Style |= yamlv3.FlowStyle
			return
		}
	}
	for _, c := range n.Content {
		flowToBlock(c)
	}
}
