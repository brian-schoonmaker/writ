package lab

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"

	"sigs.k8s.io/yaml"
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
	ErrBadName  = errors.New("want lowercase letters, digits, and dashes")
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
		if sniff(b) != KindSetup {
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
		if sniff(b) != KindScenario {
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

var kindRE = regexp.MustCompile(`(?m)^kind:[ \t]*["']?(Setup|Scenario)\b`)

// sniff is Kind for files that may not parse: one that means to be a setup
// or scenario is listed as broken rather than left out. Anything else in
// the workspace (a servers file, say) is "".
func sniff(b []byte) string {
	if k, err := Kind(b); err == nil {
		return k
	}
	if m := kindRE.FindSubmatch(b); m != nil {
		return string(m[1])
	}
	return ""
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
// (or creating setups/<name>.yaml). text is the YAML s was read from, to
// keep as it is; without it, the file changes only where s differs. It
// reports whether it created one.
func (w *Workspace) SaveSetup(s *Setup, text []byte, mode SaveMode) (SetupFile, bool, error) {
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
	if err := w.save(rel, s, text); err != nil {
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
	if _, err := os.Stat(w.path(rel)); err == nil {
		return fmt.Errorf("%s already exists but isn't a %s named %q that loads; fix or rename that file: %w", rel, kind, name, ErrConflict)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// SaveScenario writes s. Its setup may be given by name; it's stored as the
// setup's file path, as scenario files expect. text is as for SaveSetup.
func (w *Workspace) SaveScenario(s *Scenario, text []byte, mode SaveMode) (ScenarioFile, bool, error) {
	if err := s.Validate(); err != nil {
		return ScenarioFile{}, false, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	setupName, text, err := w.checkScenario(s, text)
	if err != nil {
		return ScenarioFile{}, false, err
	}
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
	if err := w.save(rel, s, text); err != nil {
		return ScenarioFile{}, false, err
	}
	return ScenarioFile{File: rel, SetupName: setupName, Scenario: s}, created, nil
}

// checkScenario checks a scenario against its setup, and points it (and the
// YAML it was read from, if any) at the setup's file. It returns the setup's
// name.
func (w *Workspace) checkScenario(s *Scenario, text []byte) (string, []byte, error) {
	name, file, err := w.resolveSetup(s.Setup)
	if err != nil {
		return "", nil, err
	}
	setup, err := w.Setup(name)
	if err != nil {
		return "", nil, err
	}
	if err := s.CheckAgents(setup.Setup); err != nil {
		return "", nil, err
	}
	if text != nil && s.Setup == name && s.Setup != file {
		if text, err = setKey(text, "setup", file); err != nil {
			return "", nil, err
		}
	}
	s.Setup = file
	return name, text, nil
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
	return os.Remove(w.path(cur.File))
}

// DeleteScenario removes a scenario.
func (w *Workspace) DeleteScenario(name string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	cur, _, err := w.Scenario(name)
	if cur.Scenario == nil {
		return err
	}
	return os.Remove(w.path(cur.File))
}

// TextFile is a setup or scenario file as it is on disk, loading or not.
type TextFile struct {
	File string `json:"file"`
	Kind string `json:"kind"`
	// Name is the setup's or scenario's name, if the file loads.
	Name string `json:"name,omitempty"`
	YAML string `json:"yaml"`
}

// Text returns a setup or scenario file by its path. Other files in the
// workspace, such as a servers file with commands in it, are ErrNotFound.
func (w *Workspace) Text(rel string) (TextFile, error) {
	out := TextFile{}
	err := w.each(w.Dir, func(at string, b []byte) {
		kind := sniff(b)
		if at != rel || (kind != KindSetup && kind != KindScenario) || (kind == KindSetup) != strings.HasPrefix(at, "setups/") {
			return
		}
		out = TextFile{File: at, Kind: kind, YAML: string(b)}
		if kind == KindSetup {
			if s, err := ParseSetup(b); err == nil {
				out.Name = s.Name
			}
		} else if s, err := ParseScenario(b); err == nil {
			out.Name = s.Name
		}
	})
	if err == nil && out.File == "" {
		err = fmt.Errorf("file %q: %w", rel, ErrNotFound)
	}
	return out, err
}

// SaveText replaces the text of a file that's there, such as one that
// doesn't load. The new text must, and no other file may have its name.
func (w *Workspace) SaveText(rel string, text []byte) (TextFile, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	cur, err := w.Text(rel)
	if err != nil {
		return TextFile{}, err
	}
	taken := func(name, file string) error {
		if file != rel {
			return fmt.Errorf("%s is already named %q: %w", file, name, ErrConflict)
		}
		return nil
	}
	if cur.Kind == KindSetup {
		s, err := ParseSetup(text)
		if err != nil {
			return TextFile{}, err
		}
		if other, err := w.Setup(s.Name); err == nil {
			if err := taken(s.Name, other.File); err != nil {
				return TextFile{}, err
			}
		}
	} else {
		s, err := ParseScenario(text)
		if err != nil {
			return TextFile{}, err
		}
		if _, text, err = w.checkScenario(s, text); err != nil {
			return TextFile{}, err
		}
		if other, _, _ := w.Scenario(s.Name); other.Scenario != nil {
			if err := taken(s.Name, other.File); err != nil {
				return TextFile{}, err
			}
		}
	}
	if err := w.write(rel, text); err != nil {
		return TextFile{}, err
	}
	return w.Text(rel)
}

// RenameSetup gives a setup another name. Its file moves if it was named
// after the setup, and the scenarios that use it follow.
func (w *Workspace) RenameSetup(name, to string) (SetupFile, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	cur, err := w.Setup(name)
	if err != nil {
		return SetupFile{}, err
	}
	if other, err := w.Setup(to); err == nil {
		return SetupFile{}, fmt.Errorf("a setup named %q already exists (%s): %w", to, other.File, ErrConflict)
	}
	rel, err := w.writeRenamed(cur.File, name, to)
	if err != nil {
		return SetupFile{}, err
	}
	if rel != cur.File {
		// Both files are there until every scenario has moved over, so one
		// that can't be written still finds its setup.
		if err := w.repoint(cur.File, rel); err != nil {
			return SetupFile{}, fmt.Errorf("%s was written, but %s is still there: %w", rel, cur.File, err)
		}
		if err := os.Remove(w.path(cur.File)); err != nil {
			return SetupFile{}, err
		}
	}
	return w.Setup(to)
}

// RenameScenario gives a scenario another name. Its file moves if it was
// named after the scenario.
func (w *Workspace) RenameScenario(name, to string) (ScenarioFile, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	cur, _, err := w.Scenario(name)
	if cur.Scenario == nil {
		return ScenarioFile{}, err
	}
	if other, _, _ := w.Scenario(to); other.Scenario != nil {
		return ScenarioFile{}, fmt.Errorf("a scenario named %q already exists (%s): %w", to, other.File, ErrConflict)
	}
	rel, err := w.writeRenamed(cur.File, name, to)
	if err != nil {
		return ScenarioFile{}, err
	}
	if rel != cur.File {
		if err := os.Remove(w.path(cur.File)); err != nil {
			return ScenarioFile{}, err
		}
	}
	out, _, err := w.Scenario(to)
	if out.Scenario != nil {
		err = nil // its setup may be missing, as before
	}
	return out, err
}

// writeRenamed writes a file with its name changed, and returns where: a new
// file if the old one was named after what's in it. It leaves the old one.
func (w *Workspace) writeRenamed(rel, name, to string) (string, error) {
	if !nameRE.MatchString(to) {
		return "", fmt.Errorf("name %q: %w", to, ErrBadName)
	}
	b, err := os.ReadFile(w.path(rel))
	if err != nil {
		return "", err
	}
	if b, err = setKey(b, "name", to); err != nil {
		return "", err
	}
	if ext := path.Ext(rel); path.Base(rel) == name+ext {
		rel = path.Join(path.Dir(rel), to+ext)
		if _, err := os.Stat(w.path(rel)); err == nil {
			return "", fmt.Errorf("%s already exists; fix or rename that file: %w", rel, ErrConflict)
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	return rel, w.write(rel, b)
}

// repoint changes every scenario that uses the setup file from to use to,
// including ones that don't load for another reason.
func (w *Workspace) repoint(from, to string) error {
	changed := map[string][]byte{}
	var errs []error
	err := w.each(w.Dir, func(rel string, b []byte) {
		var h struct {
			Setup string `json:"setup"`
		}
		if sniff(b) != KindScenario || yaml.Unmarshal(b, &h) != nil || path.Clean(h.Setup) != from {
			return
		}
		out, err := setKey(b, "setup", to)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", rel, err))
			return
		}
		changed[rel] = out
	})
	if err = errors.Join(append(errs, err)...); err != nil {
		return err
	}
	for rel, b := range changed {
		if err := w.write(rel, b); err != nil {
			return err
		}
	}
	return nil
}

// Preview is the YAML that saving v would write, valid or not: v is a
// *Setup or *Scenario.
func (w *Workspace) Preview(v any) ([]byte, error) {
	rel := ""
	switch v := v.(type) {
	case *Setup:
		if cur, err := w.Setup(v.Name); err == nil {
			rel = cur.File
		}
	case *Scenario:
		if cur, _, _ := w.Scenario(v.Name); cur.Scenario != nil {
			rel = cur.File
		}
		if _, file, err := w.resolveSetup(v.Setup); err == nil {
			v.Setup = file
		}
	}
	if rel == "" {
		return MarshalYAML(v)
	}
	return w.updated(rel, v)
}

func (w *Workspace) path(rel string) string { return filepath.Join(w.Dir, filepath.FromSlash(rel)) }

// updated is the file at rel changed to say v, or a new one.
func (w *Workspace) updated(rel string, v any) ([]byte, error) {
	b, err := os.ReadFile(w.path(rel))
	if errors.Is(err, os.ErrNotExist) {
		return MarshalYAML(v)
	}
	if err != nil {
		return nil, err
	}
	return UpdateYAML(b, v)
}

// save writes v at rel: as text says it, if given, or by updating the file.
func (w *Workspace) save(rel string, v any, text []byte) error {
	if text == nil {
		var err error
		if text, err = w.updated(rel, v); err != nil {
			return err
		}
	}
	return w.write(rel, text)
}

// write replaces the file at rel, atomically.
func (w *Workspace) write(rel string, b []byte) error {
	if len(b) > 0 && b[len(b)-1] != '\n' {
		b = append(slices.Clip(b), '\n')
	}
	path := w.path(rel)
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
