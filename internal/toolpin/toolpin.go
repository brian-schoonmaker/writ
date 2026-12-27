// Package toolpin remembers which tool definitions an operator has accepted.
// A server can change what a tool says about itself at any time: its
// description, which agents read as instructions, or its label, which decides
// what policy makes of it. The gateway holds a tool that differs from its
// accepted definition until someone looks.
package toolpin

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"time"
)

// FileName is the file's usual name, in a gateway's identity directory.
const FileName = "tools.json"

// Entry is one accepted definition.
type Entry struct {
	// Definition is the tool as the server listed it.
	Definition json.RawMessage `json:"definition"`
	AcceptedAt time.Time       `json:"acceptedAt,omitzero"`
	// AcceptedBy is empty for the definitions taken at the first start.
	AcceptedBy string `json:"acceptedBy,omitempty"`
}

// Accepted maps tool names to their accepted definitions. It is also the
// file's format, under "tools".
type Accepted map[string]Entry

type file struct {
	Tools Accepted `json:"tools"`
}

// Store keeps accepted definitions in a file, or only in memory. It is not
// safe for concurrent use.
type Store struct {
	path     string
	accepted Accepted // nil until something was accepted
}

// Open reads path, which need not exist yet. An empty path keeps definitions
// in memory.
func Open(path string) (*Store, error) {
	s := &Store{path: path}
	return s, s.Reload()
}

// Reload reads the file again, for a file that something else writes (a
// Kubernetes ConfigMap). On an error, or if the file is gone, what was
// accepted before still stands.
func (s *Store) Reload() error {
	if s.path == "" {
		return nil
	}
	b, err := os.ReadFile(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("accepted tools: %w", err)
	}
	var f file
	if err := json.Unmarshal(b, &f); err != nil {
		return fmt.Errorf("accepted tools: %s: %w", s.path, err)
	}
	if f.Tools == nil {
		return fmt.Errorf(`accepted tools: %s has no "tools"`, s.path)
	}
	for name, e := range f.Tools {
		if _, err := Digest(e.Definition); err != nil {
			return fmt.Errorf("accepted tools: %s: tool %q: %w", s.path, name, err)
		}
	}
	s.accepted = f.Tools
	return nil
}

// Empty reports that nothing was ever accepted, not even an empty list.
func (s *Store) Empty() bool { return s.accepted == nil }

// Get returns a tool's accepted definition.
func (s *Store) Get(name string) (Entry, bool) {
	e, ok := s.accepted[name]
	return e, ok
}

// Accept adds or replaces definitions, and saves them.
func (s *Store) Accept(tools Accepted) error {
	next := Accepted{}
	maps.Copy(next, s.accepted)
	maps.Copy(next, tools)
	if s.path != "" {
		if err := write(s.path, next); err != nil {
			return fmt.Errorf("accepted tools could not be saved: %w", err)
		}
	}
	s.accepted = next
	return nil
}

// Encode renders the file.
func Encode(tools Accepted) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	err := enc.Encode(file{Tools: tools})
	return b.Bytes(), err
}

// write replaces the file in one step, so a crash leaves the old one or the
// new one.
func write(path string, tools Accepted) error {
	b, err := Encode(tools)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, err = tmp.Write(b)
	if err = errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Digest identifies a definition, whatever its spacing and key order.
func Digest(definition json.RawMessage) (string, error) {
	dec := json.NewDecoder(bytes.NewReader(definition))
	dec.UseNumber() // so large numbers aren't rounded into each other
	var v map[string]any
	if err := dec.Decode(&v); err != nil {
		return "", fmt.Errorf("not a tool definition: %w", err)
	}
	if v == nil {
		return "", errors.New("not a tool definition: null")
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}
