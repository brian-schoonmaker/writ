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

	"sigs.k8s.io/yaml"
)

// ParseSetup reads a setup from YAML (or JSON) and validates it. Unknown
// fields are errors, so typos don't silently change a setup.
func ParseSetup(b []byte) (*Setup, error) {
	var s Setup
	if err := strict(b, &s); err != nil {
		return nil, err
	}
	if err := s.Validate(); err != nil {
		return nil, err
	}
	return &s, nil
}

// ParseScenario reads a scenario from YAML (or JSON) and validates it.
func ParseScenario(b []byte) (*Scenario, error) {
	var s Scenario
	if err := strict(b, &s); err != nil {
		return nil, err
	}
	if err := s.Validate(); err != nil {
		return nil, err
	}
	return &s, nil
}

func strict(b []byte, v any) error {
	j, err := yaml.YAMLToJSON(b)
	if err != nil {
		return fmt.Errorf("parse: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(j))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("parse: %w", err)
	}
	return nil
}

// Kind reports a file's kind (Setup or Scenario) without fully parsing it.
func Kind(b []byte) (string, error) {
	var h struct {
		Kind string `json:"kind"`
	}
	if err := yaml.Unmarshal(b, &h); err != nil {
		return "", fmt.Errorf("parse: %w", err)
	}
	return h.Kind, nil
}

// Loaded is a scenario with its setup, read from files.
type Loaded struct {
	Path     string
	Scenario *Scenario
	Setup    *Setup
}

// LoadScenarioFile reads a scenario and the setup it names (a path relative
// to the scenario file).
func LoadScenarioFile(path string) (*Loaded, error) {
	b, err := os.ReadFile(path) //nolint:gosec // operator-chosen scenario file
	if err != nil {
		return nil, err
	}
	sc, err := ParseScenario(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	setupPath := filepath.Join(filepath.Dir(path), sc.Setup)
	sb, err := os.ReadFile(setupPath) //nolint:gosec // named by the scenario file
	if err != nil {
		return nil, fmt.Errorf("%s: setup: %w", path, err)
	}
	st, err := ParseSetup(sb)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", setupPath, err)
	}
	return &Loaded{Path: path, Scenario: sc, Setup: st}, nil
}

// FindScenarios expands paths (files or directories, searched recursively)
// into scenario files, sorted. Setup files in directories are skipped.
func FindScenarios(paths []string) ([]string, error) {
	var out []string
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			out = append(out, p)
			continue
		}
		err = filepath.WalkDir(p, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			if ext := strings.ToLower(filepath.Ext(path)); ext != ".yaml" && ext != ".yml" {
				return nil
			}
			b, err := os.ReadFile(path) //nolint:gosec // inside a directory the operator chose
			if err != nil {
				return err
			}
			if k, err := Kind(b); err == nil && k == KindScenario {
				out = append(out, path)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no scenario files found")
	}
	sort.Strings(out)
	return out, nil
}
