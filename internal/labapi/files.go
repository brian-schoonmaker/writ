package labapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/brian-schoonmaker/writ/internal/lab"
)

// listing is a list of files, and any that don't load (so the console can
// show them instead of hiding them).
type listing[T any] struct {
	Items   []T           `json:"items"`
	Invalid []lab.Invalid `json:"invalid"`
}

// fileView is one file: its parsed form, path, and the YAML on disk.
type fileView[T any] struct {
	File string `json:"file"`
	Item T      `json:"item"`
	YAML string `json:"yaml"`
}

// text is a file as it is on disk.
func (s *Server) text(file string) string {
	f, _ := s.WS.Text(file)
	return f.YAML
}

// readItem reads a setup or scenario to save: its JSON form, or
// {"yaml": "..."} to keep the text as it is. It answers bad requests itself.
func readItem[T any](w http.ResponseWriter, r *http.Request, parse func([]byte) (*T, error)) (*T, []byte, bool) {
	var body json.RawMessage
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return nil, nil, false
	}
	if text := yamlIn(body); text != nil {
		v, err := parse(text)
		if err != nil {
			writeInvalid(w, err)
			return nil, nil, false
		}
		return v, text, true
	}
	v := new(T)
	if err := strictJSON(bytes.NewReader(body), v); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return nil, nil, false
	}
	return v, nil, true
}

// yamlIn is the text in {"yaml": "..."}, or nil if body is something else.
func yamlIn(body []byte) []byte {
	var wrapped struct {
		YAML *string `json:"yaml"`
	}
	if json.Unmarshal(body, &wrapped) != nil || wrapped.YAML == nil {
		return nil
	}
	return []byte(*wrapped.YAML)
}

// preview shows the YAML that saving a setup or scenario would write.
func (s *Server) preview(w http.ResponseWriter, r *http.Request) {
	var body json.RawMessage
	err := readJSON(r, &body)
	var kind string
	if err == nil {
		kind, err = lab.Kind(body)
	}
	var v any = &lab.Setup{}
	if kind == lab.KindScenario {
		v = &lab.Scenario{}
	} else if err == nil && kind != lab.KindSetup {
		err = fmt.Errorf("kind %q: want Setup or Scenario", kind)
	}
	if err == nil {
		err = strictJSON(bytes.NewReader(body), v)
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	y, err := s.WS.Preview(v)
	if err != nil {
		writeLabError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"yaml": string(y)})
}

func (s *Server) getFile(w http.ResponseWriter, r *http.Request) {
	f, err := s.WS.Text(r.URL.Query().Get("path"))
	if err != nil {
		writeLabError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, f)
}

func (s *Server) putFile(w http.ResponseWriter, r *http.Request) {
	var in struct {
		YAML string `json:"yaml"`
	}
	if err := readJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	file := r.URL.Query().Get("path")
	if _, err := s.WS.Text(file); err != nil {
		writeLabError(w, err)
		return
	}
	f, err := s.WS.SaveText(file, []byte(in.YAML))
	switch {
	case errors.Is(err, lab.ErrConflict):
		writeLabError(w, err)
	case err != nil:
		writeInvalid(w, err)
	default:
		writeJSON(w, http.StatusOK, f)
	}
}

// newName reads a rename's {"name": "..."}.
func newName(w http.ResponseWriter, r *http.Request) (string, bool) {
	var in struct {
		Name string `json:"name"`
	}
	if err := readJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return "", false
	}
	return in.Name, true
}

// writeRenameError: a name that won't do is the caller's to fix.
func writeRenameError(w http.ResponseWriter, err error) {
	if errors.Is(err, lab.ErrBadName) {
		writeInvalid(w, err)
		return
	}
	writeLabError(w, err)
}

func (s *Server) renameSetup(w http.ResponseWriter, r *http.Request) {
	to, ok := newName(w, r)
	if !ok {
		return
	}
	f, err := s.WS.RenameSetup(r.PathValue("name"), to)
	if err != nil {
		writeRenameError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, fileView[*lab.Setup]{File: f.File, Item: f.Setup, YAML: s.text(f.File)})
}

func (s *Server) renameScenario(w http.ResponseWriter, r *http.Request) {
	to, ok := newName(w, r)
	if !ok {
		return
	}
	f, err := s.WS.RenameScenario(r.PathValue("name"), to)
	if err != nil {
		writeRenameError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, scenarioView{fileView[*lab.Scenario]{File: f.File, Item: f.Scenario, YAML: s.text(f.File)}, f.SetupName})
}

func (s *Server) listSetups(w http.ResponseWriter, _ *http.Request) {
	items, bad, err := s.WS.Setups()
	if err != nil {
		writeLabError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, listing[lab.SetupFile]{Items: nonNil(items), Invalid: nonNil(bad)})
}

func (s *Server) getSetup(w http.ResponseWriter, r *http.Request) {
	f, err := s.WS.Setup(r.PathValue("name"))
	if err != nil {
		writeLabError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, fileView[*lab.Setup]{File: f.File, Item: f.Setup, YAML: s.text(f.File)})
}

// saveMode reads a PUT's If-None-Match: "*" creates and never replaces, so
// a new item can't silently overwrite one with the same name.
func saveMode(r *http.Request) lab.SaveMode {
	if r.Header.Get("If-None-Match") == "*" {
		return lab.CreateOnly
	}
	return lab.Replace
}

func (s *Server) putSetup(w http.ResponseWriter, r *http.Request) {
	st, text, ok := readItem(w, r, lab.ParseSetup)
	if !ok {
		return
	}
	if st.Name != r.PathValue("name") {
		writeError(w, http.StatusBadRequest, "the setup's name must match the URL")
		return
	}
	f, created, err := s.WS.SaveSetup(st, text, saveMode(r))
	if err != nil {
		if errors.Is(err, lab.ErrNotFound) || errors.Is(err, lab.ErrConflict) {
			writeLabError(w, err)
		} else {
			writeInvalid(w, err)
		}
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, fileView[*lab.Setup]{File: f.File, Item: f.Setup, YAML: s.text(f.File)})
}

func (s *Server) deleteSetup(w http.ResponseWriter, r *http.Request) {
	if err := s.WS.DeleteSetup(r.PathValue("name")); err != nil {
		writeLabError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// scenarioView adds the setup's name to a scenario file.
type scenarioView struct {
	fileView[*lab.Scenario]
	SetupName string `json:"setupName"`
}

func (s *Server) listScenarios(w http.ResponseWriter, _ *http.Request) {
	items, bad, err := s.WS.Scenarios()
	if err != nil {
		writeLabError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, listing[lab.ScenarioFile]{Items: nonNil(items), Invalid: nonNil(bad)})
}

func (s *Server) getScenario(w http.ResponseWriter, r *http.Request) {
	f, _, err := s.WS.Scenario(r.PathValue("name"))
	if f.Scenario == nil {
		writeLabError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, scenarioView{fileView[*lab.Scenario]{File: f.File, Item: f.Scenario, YAML: s.text(f.File)}, f.SetupName})
}

func (s *Server) putScenario(w http.ResponseWriter, r *http.Request) {
	sc, text, ok := readItem(w, r, lab.ParseScenario)
	if !ok {
		return
	}
	if sc.Name != r.PathValue("name") {
		writeError(w, http.StatusBadRequest, "the scenario's name must match the URL")
		return
	}
	f, created, err := s.WS.SaveScenario(sc, text, saveMode(r))
	switch {
	case errors.Is(err, lab.ErrNotFound):
		writeJSON(w, http.StatusUnprocessableEntity, apiError{Error: "invalid", Problems: []string{err.Error()}})
		return
	case errors.Is(err, lab.ErrConflict):
		writeLabError(w, err)
		return
	case err != nil:
		writeInvalid(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, scenarioView{fileView[*lab.Scenario]{File: f.File, Item: f.Scenario, YAML: s.text(f.File)}, f.SetupName})
}

func (s *Server) deleteScenario(w http.ResponseWriter, r *http.Request) {
	if err := s.WS.DeleteScenario(r.PathValue("name")); err != nil {
		writeLabError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
