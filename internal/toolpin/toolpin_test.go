package toolpin

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestStoreSurvivesARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	s, err := Open(path)
	if err != nil || !s.Empty() {
		t.Fatalf("a new store: empty=%v, %v", s.Empty(), err)
	}
	def := json.RawMessage(`{"name":"a","description":"<b> & \u200b"}`)
	want, _ := Digest(def)
	if err := s.Accept(Accepted{"a": {Definition: def, AcceptedBy: "bob"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Accept(Accepted{"b": {Definition: json.RawMessage(`{"name":"b"}`)}}); err != nil {
		t.Fatal(err)
	}
	again, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	e, ok := again.Get("a")
	if got, _ := Digest(e.Definition); !ok || got != want || e.AcceptedBy != "bob" {
		t.Errorf("a after a restart: %+v", e)
	}
	if _, ok := again.Get("b"); !ok {
		t.Error("b is gone")
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
	if left, _ := filepath.Glob(path + ".*"); len(left) > 0 {
		t.Errorf("temporary files left: %v", left)
	}
}

// Accepting nothing is not the same as never having looked: a server whose
// first list was empty doesn't get its next one accepted unseen.
func TestAnEmptyListIsStillAList(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	s, _ := Open(path)
	if err := s.Accept(Accepted{}); err != nil {
		t.Fatal(err)
	}
	if again, err := Open(path); err != nil || again.Empty() {
		t.Errorf("empty=%v, %v", again.Empty(), err)
	}
}

func TestReloadKeepsWhatItHadOnABadFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	s, _ := Open(path)
	if err := s.Accept(Accepted{"a": {Definition: json.RawMessage(`{"name":"a"}`)}}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{``, `{`, `{}`, `{"tools":null}`, `{"tools":{"a":{}}}`, `{"tools":{"a":{"definition":null}}}`, `{"tools":{"a":{"definition":"x"}}}`} {
		if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if s.Reload() == nil {
			t.Errorf("%q was read without an error", bad)
		}
		if _, err := Open(path); err == nil {
			t.Errorf("%q was opened without an error", bad)
		}
		if _, ok := s.Get("a"); !ok {
			t.Fatalf("%q lost the accepted tools", bad)
		}
	}
	_ = os.Remove(path)
	if err := s.Reload(); err != nil || s.Empty() {
		t.Errorf("a missing file: empty=%v, %v", s.Empty(), err)
	}
}

func TestDigest(t *testing.T) {
	d := func(s string) string {
		t.Helper()
		got, err := Digest(json.RawMessage(s))
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if d(`{"a":1,"b":{"c":2,"d":3}}`) != d(` { "b": {"d":3,"c":2}, "a":1 }`) {
		t.Error("spacing or key order changed the digest")
	}
	for _, other := range []string{`{"a":2}`, `{"a":"1"}`, `{"a":1,"b":null}`, `{"a":10000000000000000001}`} {
		if d(`{"a":1}`) == d(other) || d(`{"a":10000000000000000000}`) == d(other) {
			t.Errorf("%s has the same digest", other)
		}
	}
}
