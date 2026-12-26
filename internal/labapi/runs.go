package labapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/brian-schoonmaker/writ/internal/lab"
)

// Run statuses.
const (
	RunRunning = "running"
	RunDone    = "done"
)

const (
	maxRuns       = 100              // kept in memory, newest
	maxConcurrent = 8                // runs at once (a comparison starts one per setup)
	runTimeout    = 30 * time.Minute // per run (human steps wait for people)
)

// run is one scenario run, live or finished.
type run struct {
	mu       sync.Mutex
	ID       string           `json:"id"`
	Status   string           `json:"status"`
	Scenario string           `json:"scenario"`
	Setup    string           `json:"setup"`
	Started  time.Time        `json:"started"`
	Steps    []lab.StepResult `json:"steps"`
	Result   *lab.Result      `json:"result,omitempty"`
	// Human is what a human step is waiting for a person to decide.
	Human *lab.HumanPrompt `json:"human,omitempty"`
	// Spec is the scenario of a run of unsaved edits, so they can be edited
	// again (nil when a saved scenario ran).
	Spec  *lab.Scenario `json:"scenarioSpec,omitempty"`
	inbox *lab.HumanInbox
	stop  context.CancelFunc
	subs  []chan event
}

type event struct {
	name string
	data any
}

// summary is a run without its steps, for lists.
type summary struct {
	ID         string    `json:"id"`
	Status     string    `json:"status"`
	Scenario   string    `json:"scenario"`
	Setup      string    `json:"setup"`
	Started    time.Time `json:"started"`
	Passed     *bool     `json:"passed,omitempty"`
	Stopped    bool      `json:"stopped,omitempty"`
	DurationMS int64     `json:"durationMs,omitempty"`
	StepCount  int       `json:"stepCount"`
	// Unsaved: the run was of unsaved edits, not the saved scenario.
	Unsaved bool `json:"unsaved,omitempty"`
}

func (r *run) summary() summary {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := summary{ID: r.ID, Status: r.Status, Scenario: r.Scenario, Setup: r.Setup, Started: r.Started, StepCount: len(r.Steps), Unsaved: r.Spec != nil}
	if r.Result != nil {
		p := r.Result.Passed
		s.Passed, s.Stopped, s.DurationMS = &p, r.Result.Stopped, r.Result.DurationMS
	}
	return s
}

// snapshot is a copy safe to encode.
func (r *run) snapshot() map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	m := map[string]any{
		"id": r.ID, "status": r.Status, "scenario": r.Scenario, "setup": r.Setup,
		"started": r.Started, "steps": append([]lab.StepResult{}, r.Steps...), "result": r.Result, "human": r.Human,
	}
	if r.Spec != nil {
		m["scenarioSpec"], m["unsaved"] = r.Spec, true
	}
	return m
}

func (r *run) publish(e event) {
	for _, c := range r.subs {
		select {
		case c <- e:
		default: // a slow client misses live events; it can GET the run
		}
	}
}

type runStore struct {
	mu    sync.Mutex
	byID  map[string]*run
	order []string
	sem   chan struct{}
}

func (rs *runStore) add(r *run) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if rs.byID == nil {
		rs.byID = map[string]*run{}
	}
	rs.byID[r.ID] = r
	rs.order = append(rs.order, r.ID)
	for len(rs.order) > maxRuns {
		delete(rs.byID, rs.order[0])
		rs.order = rs.order[1:]
	}
}

func (rs *runStore) get(id string) (*run, bool) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	r, ok := rs.byID[id]
	return r, ok
}

// runRequest names what to run. Either a saved scenario (by name), or a
// scenario spec (e.g. unsaved edits); the setup is the scenario's own
// unless setup (a saved setup's name) or setupSpec overrides it, which is
// how the console compares one scenario across setups.
type runRequest struct {
	Scenario     string        `json:"scenario,omitempty"`
	ScenarioSpec *lab.Scenario `json:"scenarioSpec,omitempty"`
	Setup        string        `json:"setup,omitempty"`
	SetupSpec    *lab.Setup    `json:"setupSpec,omitempty"`
}

func (s *Server) startRun(w http.ResponseWriter, r *http.Request) {
	var req runRequest
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	sc, setup, status, err := s.resolveRun(req)
	if err != nil {
		writeJSON(w, status, apiError{Error: "can't run", Problems: problems(err)})
		return
	}
	if s.runs.sem == nil {
		s.runs.mu.Lock()
		if s.runs.sem == nil {
			s.runs.sem = make(chan struct{}, maxConcurrent)
		}
		s.runs.mu.Unlock()
	}
	select {
	case s.runs.sem <- struct{}{}:
	default:
		writeError(w, http.StatusTooManyRequests, fmt.Sprintf("%d runs are already in progress; try again when one finishes", maxConcurrent))
		return
	}

	ctx, stop := context.WithTimeout(context.Background(), runTimeout)
	rn := &run{ID: "run_" + randomID(), Status: RunRunning, Scenario: sc.Name, Setup: setup.Name, Started: time.Now(), Steps: []lab.StepResult{}, Spec: req.ScenarioSpec, inbox: lab.NewHumanInbox(), stop: stop}
	s.runs.add(rn)
	go func() {
		defer func() { <-s.runs.sem }()
		defer stop()
		res := lab.RunWith(ctx, setup, sc, lab.Options{
			Log:     s.Log,
			Servers: s.Servers,
			Spans:   s.Spans,
			Human:   rn.inbox,
			OnHuman: func(p lab.HumanPrompt) {
				rn.mu.Lock()
				defer rn.mu.Unlock()
				rn.Human = &p
				rn.publish(event{"human", p})
			},
			OnStep: func(st lab.StepResult) {
				rn.mu.Lock()
				defer rn.mu.Unlock()
				if rn.Human != nil && rn.Human.Step == st.Index {
					rn.Human = nil
				}
				rn.Steps = append(rn.Steps, st)
				rn.publish(event{"step", st})
			},
		})
		rn.mu.Lock()
		defer rn.mu.Unlock()
		// Spans are attached after OnStep; keep the result's steps.
		rn.Steps, rn.Result, rn.Status, rn.Human = res.Steps, res, RunDone, nil
		rn.publish(event{"done", res})
		for _, c := range rn.subs {
			close(c)
		}
		rn.subs = nil
		s.Log.Info("lab run finished", "run", rn.ID, "scenario", sc.Name, "setup", setup.Name, "passed", res.Passed)
	}()
	writeJSON(w, http.StatusAccepted, rn.summary())
}

func (s *Server) resolveRun(req runRequest) (*lab.Scenario, *lab.Setup, int, error) {
	if (req.Scenario == "") == (req.ScenarioSpec == nil) {
		return nil, nil, http.StatusBadRequest, fmt.Errorf("give exactly one of scenario (a saved scenario's name) or scenarioSpec")
	}
	if req.Setup != "" && req.SetupSpec != nil {
		return nil, nil, http.StatusBadRequest, fmt.Errorf("give at most one of setup or setupSpec")
	}
	sc := req.ScenarioSpec
	var setup *lab.Setup
	if req.Scenario != "" {
		f, st, err := s.WS.Scenario(req.Scenario)
		if f.Scenario == nil {
			return nil, nil, http.StatusNotFound, err
		}
		sc, setup = f.Scenario, st
		if err != nil && req.Setup == "" && req.SetupSpec == nil {
			return nil, nil, http.StatusUnprocessableEntity, err
		}
	} else if err := sc.Validate(); err != nil {
		return nil, nil, http.StatusUnprocessableEntity, err
	}
	switch {
	case req.SetupSpec != nil:
		if err := req.SetupSpec.Validate(); err != nil {
			return nil, nil, http.StatusUnprocessableEntity, err
		}
		setup = req.SetupSpec
	case req.Setup != "":
		f, err := s.WS.Setup(req.Setup)
		if err != nil {
			return nil, nil, http.StatusNotFound, err
		}
		setup = f.Setup
	case setup == nil:
		st, err := s.WS.ResolveSetup(sc.Setup)
		if err != nil {
			return nil, nil, http.StatusUnprocessableEntity, fmt.Errorf("setup %q: %w", sc.Setup, err)
		}
		setup = st
	}
	return sc, setup, 0, nil
}

// cancelRun stops a run where it is. What it already did stays done.
func (s *Server) cancelRun(w http.ResponseWriter, r *http.Request) {
	rn, ok := s.runs.get(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "no such run (the lab keeps the last 100)")
		return
	}
	rn.mu.Lock()
	finished := rn.Result != nil
	rn.mu.Unlock()
	if finished {
		writeError(w, http.StatusConflict, "this run has already finished")
		return
	}
	rn.stop()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listRuns(w http.ResponseWriter, _ *http.Request) {
	s.runs.mu.Lock()
	ids := append([]string(nil), s.runs.order...)
	s.runs.mu.Unlock()
	out := []summary{}
	for i := len(ids) - 1; i >= 0; i-- {
		if r, ok := s.runs.get(ids[i]); ok {
			out = append(out, r.summary())
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": out})
}

func (s *Server) getRun(w http.ResponseWriter, r *http.Request) {
	rn, ok := s.runs.get(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "no such run (the lab keeps the last 100)")
		return
	}
	writeJSON(w, http.StatusOK, rn.snapshot())
}

// runEvents streams a run as server-sent events: a "step" event per
// finished step (earlier steps first, for late subscribers), then one
// "done" event with the whole result.
func (s *Server) runEvents(w http.ResponseWriter, r *http.Request) {
	rn, ok := s.runs.get(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "no such run (the lab keeps the last 100)")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	rn.mu.Lock()
	past := append([]lab.StepResult(nil), rn.Steps...)
	result := rn.Result
	human := rn.Human
	var c chan event
	if result == nil {
		c = make(chan event, 64)
		rn.subs = append(rn.subs, c)
	}
	rn.mu.Unlock()

	send := func(name string, data any) {
		b, _ := json.Marshal(data)
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, b)
		flusher.Flush()
	}
	if result != nil { // finished: replay its (final) steps, then done
		for _, st := range result.Steps {
			send("step", st)
		}
		send("done", result)
		return
	}
	for _, st := range past {
		send("step", st)
	}
	if human != nil {
		send("human", human)
	}
	for {
		select {
		case e, ok := <-c:
			if !ok {
				return
			}
			send(e.name, e.data)
		case <-r.Context().Done():
			rn.mu.Lock()
			for i, sc := range rn.subs {
				if sc == c {
					rn.subs = append(rn.subs[:i], rn.subs[i+1:]...)
					break
				}
			}
			rn.mu.Unlock()
			return
		}
	}
}

func randomID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// decide hands a person's decision to the run's waiting human step. The
// approver policy applies: a refused person gets 200 with accepted false and
// the reasons, and the step keeps waiting.
func (s *Server) decide(w http.ResponseWriter, r *http.Request) {
	rn, ok := s.runs.get(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "no such run (the lab keeps the last 100)")
		return
	}
	var d lab.Decision
	if err := readJSON(r, &d); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Signed in, you decide as yourself: the approver policy sees who you
	// are, not who you say you are.
	if u, ok := userFrom(r.Context()); ok {
		if d.By != "" && !strings.EqualFold(d.By, u.Email) {
			writeError(w, http.StatusForbidden, "you can only decide as yourself ("+u.Email+")")
			return
		}
		d.By = u.Email
	}
	if d.By == "" {
		writeError(w, http.StatusBadRequest, "by (the email of the person deciding) is required")
		return
	}
	reply, err := rn.inbox.Decide(r.Context(), d)
	switch {
	case errors.Is(err, lab.ErrNothingToDecide):
		writeError(w, http.StatusConflict, "this run isn't waiting for a person")
	case err != nil:
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		writeJSON(w, http.StatusOK, reply)
	}
}
