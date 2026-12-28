package replay_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/brian-schoonmaker/writ/internal/audit"
	"github.com/brian-schoonmaker/writ/internal/identity"
	"github.com/brian-schoonmaker/writ/internal/policy"
	"github.com/brian-schoonmaker/writ/internal/replay"
)

type events []audit.Event

func (e events) List(context.Context, audit.Query) ([]audit.Event, error) {
	return e, nil
}

type engine func(policy.Input, time.Time) (policy.Decision, error)

func (e engine) DecideAt(_ context.Context, in policy.Input, now time.Time) (policy.Decision, error) {
	return e(in, now)
}

var noon = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

// event is a finished call that policy decided.
func event(id int64, tool string, change func(*audit.Event)) audit.Event {
	ev := audit.Event{ID: id, Time: noon.Add(time.Duration(id) * time.Minute), Upstream: "u", Tool: tool, Class: "write",
		Args: json.RawMessage(`{}`), Outcome: audit.OK, DecisionID: "d"}
	if change != nil {
		change(&ev)
	}
	return ev
}

func run(t *testing.T, e engine, tokens []identity.Record, evs ...audit.Event) replay.Report {
	t.Helper()
	rep, err := replay.Run(t.Context(), e, events(evs), tokens, noon, noon.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

// What a call's record says policy decided, and whether it was asked at all.
func TestVerdictThen(t *testing.T) {
	allow := engine(func(policy.Input, time.Time) (policy.Decision, error) { return policy.Decision{Allow: true}, nil })
	for name, tc := range map[string]struct {
		change func(*audit.Event)
		want   replay.Verdict // "" = not asked
	}{
		"ran":                        {nil, replay.Allowed},
		"ran, and the tool failed":   {func(ev *audit.Event) { ev.Outcome = audit.ToolError }, replay.Allowed},
		"upstream was down":          {func(ev *audit.Event) { ev.Outcome = audit.Unavailable }, replay.Allowed},
		"refused":                    {func(ev *audit.Event) { ev.Outcome, ev.Error = audit.Denied, "no" }, replay.Denied},
		"approved":                   {func(ev *audit.Event) { ev.ApprovalID, ev.Approver = "apr-1", "bob" }, replay.Approval},
		"a person said no":           {func(ev *audit.Event) { ev.ApprovalID, ev.Outcome = "apr-1", audit.Denied }, replay.Approval},
		"nobody could be asked":      {func(ev *audit.Event) { ev.Outcome, ev.Error = audit.Denied, "approval required (x), but …" }, replay.Approval},
		"over the call limit":        {func(ev *audit.Event) { ev.Outcome, ev.DecisionID = audit.Denied, "" }, ""},
		"the gateway stopped before": {func(ev *audit.Event) { ev.Outcome, ev.DecisionID = audit.Started, "" }, ""},
	} {
		rep := run(t, allow, nil, event(1, "x", tc.change))
		got := replay.Verdict("")
		switch {
		case rep.Same == 1:
			got = replay.Allowed
		case len(rep.Changes) == 1:
			got = rep.Changes[0].Then
		}
		if got != tc.want || (rep.Undecided == 1) != (tc.want == "") {
			t.Errorf("%s: %q, %+v", name, got, rep)
		}
	}
}

// The policy is given what it was given then.
func TestInputIsTheCalls(t *testing.T) {
	var in policy.Input
	var at time.Time
	e := engine(func(i policy.Input, now time.Time) (policy.Decision, error) {
		in, at = i, now
		return policy.Decision{Allow: true}, nil
	})
	tokens := []identity.Record{{ID: "tok_1", Agent: "bot", OnBehalfOf: "alice", Task: "t", Scopes: []string{"u:write"}}}
	rep := run(t, e, tokens, event(1, "x", func(ev *audit.Event) {
		ev.Agent, ev.OnBehalfOf, ev.TokenID, ev.Client, ev.Session = "bot", "alice", "tok_1", "c/1", "s"
		ev.Args = json.RawMessage(`{"n":9007199254740993,"password":"[REDACTED]"}`)
		ev.Resources = json.RawMessage(`[{"type":"service","id":"srv-1","environmentId":"evm-1","resolved":true}]`)
	}))
	if in.Agent == nil || in.Agent.Task != "t" || in.Agent.Scopes[0] != "u:write" || in.Agent.OnBehalfOf != "alice" ||
		in.Client != "c/1" || in.Session != "s" || in.Tool.Class != policy.Write || in.Upstream != "u" {
		t.Errorf("input: %+v", in)
	}
	if in.Args["n"] != json.Number("9007199254740993") || len(in.Resources) != 1 || in.Resources[0].EnvironmentID != "evm-1" || !in.Resources[0].Resolved {
		t.Errorf("args %v, resources %+v", in.Args, in.Resources)
	}
	if !at.Equal(noon.Add(time.Minute)) {
		t.Errorf("decided as of %s", at)
	}
	if rep.Incomplete != 1 {
		t.Errorf("hidden arguments: %+v", rep)
	}

	rep = run(t, e, nil, event(1, "x", func(ev *audit.Event) { ev.Resources, _ = json.Marshal([]policy.Resource{policy.NotLookedUp}) }))
	if rep.Incomplete != 1 || len(in.Resources) != 1 || in.Resources[0].Resolved {
		t.Errorf("a target that wasn't looked up: %+v, resources %+v", rep, in.Resources)
	}

	rep = run(t, e, tokens, event(1, "x", func(ev *audit.Event) { ev.Agent, ev.TokenID = "bot", "tok_gone" }))
	if rep.NoToken != 1 || rep.Replayed != 0 {
		t.Errorf("a token that isn't on record: %+v", rep)
	}
	if run(t, e, nil, event(1, "x", nil)); in.Agent != nil || in.Resources == nil {
		t.Errorf("anonymous: %+v", in)
	}
}

func TestChangesAreGroupedStrictestFirst(t *testing.T) {
	e := engine(func(in policy.Input, _ time.Time) (policy.Decision, error) {
		switch in.Tool.Name {
		case "stop":
			return policy.Decision{Reasons: []string{"a", "b"}}, nil
		case "ask":
			return policy.Decision{RequireApproval: true, Reasons: []string{"ask"}}, nil
		case "break":
			return policy.Decision{Allow: true}, errors.New("boom")
		}
		return policy.Decision{Allow: true}, nil
	})
	refused := func(ev *audit.Event) { ev.Outcome, ev.Error = audit.Denied, "was refused" }
	rep := run(t, e, nil, event(1, "free", refused), event(2, "ask", nil), event(3, "stop", nil), event(4, "stop", nil), event(5, "break", nil), event(6, "same", nil))
	want := []replay.Change{
		{Then: "allowed", Now: "denied", Tool: "stop", Reasons: "a; b", Calls: 2, LastID: 4},
		{Then: "allowed", Now: "denied", Tool: "break", Reasons: "the policy could not be evaluated: boom", Calls: 1, LastID: 5},
		{Then: "allowed", Now: "approval", Tool: "ask", Reasons: "ask", Calls: 1, LastID: 2},
		{Then: "denied", Now: "allowed", Tool: "free", Reasons: "was refused", Calls: 1, LastID: 1},
	}
	if len(rep.Changes) != len(want) || rep.Same != 1 || rep.Replayed != 6 {
		t.Fatalf("%+v", rep)
	}
	for i, c := range rep.Changes {
		c.Last = time.Time{}
		if c != want[i] {
			t.Errorf("%d: %+v\nwant %+v", i, c, want[i])
		}
	}
}

// A rule about the time of day sees when the call was made.
func TestRulesSeeTheCallsTime(t *testing.T) {
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("../../policies")); err != nil {
		t.Fatal(err)
	}
	rule := "package writ.authz\n\ndeny contains \"too late in the day\" if {\n\t[h, _, _] := time.clock(time.now_ns())\n\th >= 13\n}\n"
	if err := os.WriteFile(filepath.Join(dir, "writ", "hours.rego"), []byte(rule), 0o600); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(t.TempDir(), "s.json")
	if err := os.WriteFile(settings, []byte(`{"allow_anonymous": true, "upstreams": {"u": {}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	opa, _, err := policy.NewOPAFromDir(t.Context(), dir, settings, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { opa.Close(context.Background()) })
	rep, err := replay.Run(t.Context(), opa, events{event(1, "early", nil), event(61, "late", nil)}, nil, noon, noon.Add(2*time.Hour))
	if err != nil || rep.Same != 1 || len(rep.Changes) != 1 || rep.Changes[0].Tool != "late" || rep.Changes[0].Reasons != "too late in the day" {
		t.Errorf("%+v %v", rep, err)
	}
}
