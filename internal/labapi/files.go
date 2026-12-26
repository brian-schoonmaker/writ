package labapi

import (
	"errors"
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
	y, _ := lab.MarshalYAML(f.Setup)
	writeJSON(w, http.StatusOK, fileView[*lab.Setup]{File: f.File, Item: f.Setup, YAML: string(y)})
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
	var st lab.Setup
	if err := readJSON(r, &st); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if st.Name != r.PathValue("name") {
		writeError(w, http.StatusBadRequest, "the setup's name must match the URL")
		return
	}
	f, created, err := s.WS.SaveSetup(&st, saveMode(r))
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
	y, _ := lab.MarshalYAML(f.Setup)
	writeJSON(w, status, fileView[*lab.Setup]{File: f.File, Item: f.Setup, YAML: string(y)})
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
	y, _ := lab.MarshalYAML(f.Scenario)
	writeJSON(w, http.StatusOK, scenarioView{fileView[*lab.Scenario]{File: f.File, Item: f.Scenario, YAML: string(y)}, f.SetupName})
}

func (s *Server) putScenario(w http.ResponseWriter, r *http.Request) {
	var sc lab.Scenario
	if err := readJSON(r, &sc); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if sc.Name != r.PathValue("name") {
		writeError(w, http.StatusBadRequest, "the scenario's name must match the URL")
		return
	}
	f, created, err := s.WS.SaveScenario(&sc, saveMode(r))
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
	y, _ := lab.MarshalYAML(f.Scenario)
	writeJSON(w, status, scenarioView{fileView[*lab.Scenario]{File: f.File, Item: f.Scenario, YAML: string(y)}, f.SetupName})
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
