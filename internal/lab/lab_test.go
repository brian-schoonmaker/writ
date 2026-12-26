package lab_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brian-schoonmaker/writ/internal/lab"
)

const devSetup = `
apiVersion: writ.dev/v1alpha1
kind: Setup
name: dev
upstream: {kind: render-sim}
agents:
  - {name: docs-bot, scopes: [render:read]}
  - {name: deploy-bot, onBehalfOf: alice, scopes: [render:destructive]}
`

func mustSetup(t *testing.T, y string) *lab.Setup {
	t.Helper()
	s, err := lab.ParseSetup([]byte(y))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func mustScenario(t *testing.T, y string) *lab.Scenario {
	t.Helper()
	s, err := lab.ParseScenario([]byte(y))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func scenario(steps string) string {
	return "apiVersion: writ.dev/v1alpha1\nkind: Scenario\nname: t\nsetup: dev\nsteps:\n" + steps
}

func TestParseRejectsMistakes(t *testing.T) {
	setups := map[string]struct{ y, want string }{
		"wrong version": {strings.Replace(devSetup, "v1alpha1", "v9", 1), "apiVersion"},
		"typo'd field":  {devSetup + "\nagnets: []\n", `unknown field "agnets"`},
		"bad upstream":  {strings.Replace(devSetup, "render-sim", "render-real", 1), `upstream.kind "render-real"`},
		"bad name":      {strings.Replace(devSetup, "name: dev", "name: Dev Setup", 1), "name"},
		"no scopes":     {devSetup + "  - {name: idle-bot, scopes: []}\n", "at least one scope"},
		"dup agent":     {devSetup + "  - {name: docs-bot, scopes: [render:read]}\n", "duplicate agent"},

		"typo'd scope":       {devSetup + "  - {name: x, scopes: [render:raed]}\n", `agents[2] (x): invalid scope "render:raed"`},
		"scope with no kind": {devSetup + "  - {name: x, scopes: [banana]}\n", `invalid scope "banana"`},
		"long-lived token":   {devSetup + "  - {name: x, scopes: [render:read], ttl: 999h}\n", "ttl 999h0m0s exceeds the maximum of 24h0m0s"},
		"agent name":         {devSetup + "  - {name: my bot, scopes: [render:read]}\n", "agent and on-behalf-of names"},
		"typo'd mode":        {devSetup + "policy: {data: {upstreams: {render: {mode: raedonly}}}}\n", "policy.data.upstreams.render.mode: raedonly: want readwrite or readonly"},
		"default mode":       {devSetup + "policy: {data: {default_mode: rw}}\n", "policy.data.default_mode"},
		"protected action":   {devSetup + "policy: {data: {upstreams: {render: {protected_action: ask}}}}\n", "want deny or approve"},
		"approval timeout":   {devSetup + "policy: {data: {upstreams: {render: {approval_timeout_seconds: 0}}}}\n", "want a number above 0"},
		"anonymous":          {devSetup + "policy: {data: {allow_anonymous: \"yes\"}}\n", "want true or false"},
		"tool classes":       {strings.Replace(devSetup, "kind: render-sim", "kind: render-sim, toolClasses: {trigger_deploy: raed}", 1), `upstream.toolClasses: tool trigger_deploy: class "raed"`},
		"approval classes":   {devSetup + "policy: {data: {upstreams: {render: {approval_classes: [destuctive]}}}}\n", "want read or write or destructive"},
		"approvers":          {devSetup + "policy: {data: {approvers: {render: bob@example.com}}}\n", "policy.data.approvers.render: want a list"},
	}
	for name, tc := range setups {
		if _, err := lab.ParseSetup([]byte(tc.y)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("setup %s: err %v, want %q", name, err, tc.want)
		}
	}
	scenarios := map[string]struct{ steps, want string }{
		"no steps":          {"", "at least one step"},
		"two actions":       {"  - {call: {tool: x}, revoke: {agent: a}}\n", "exactly one of"},
		"no action":         {"  - {name: nothing}\n", "exactly one of"},
		"call without tool": {"  - {call: {agent: a}}\n", "call.tool is required"},
		"approve no by":     {"  - {approve: {}}\n", "by (the approver's email)"},
		"unknown step ref":  {"  - {approve: {step: later, by: b@x}}\n  - {name: later, call: {tool: x}}\n", "no earlier step"},
		"tamper column":     {"  - {tamper: {seq: 1, set: {hash: x}}}\n", `unknown column "hash"`},
		"tamper both":       {"  - {tamper: {seq: 1, delete: true, set: {agent: x}}}\n", "exactly one of set or delete"},
		"bad decision":      {"  - {call: {tool: x}, expect: {decision: maybe}}\n", "expect.decision"},
		"bad duration":      {"  - {wait: soon}\n", "parse"},
	}
	for name, tc := range scenarios {
		if _, err := lab.ParseScenario([]byte(scenario(tc.steps))); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("scenario %s: err %v, want %q", name, err, tc.want)
		}
	}
}

func TestPolicyDataMerges(t *testing.T) {
	b, err := lab.PolicyData(lab.PolicySpec{Data: map[string]any{
		"allow_anonymous": false,
		"upstreams": map[string]any{"render": map[string]any{
			"protected_action":       "approve",
			"protected_environments": []any{"production", "staging"},
		}},
		"approvers": nil,
	}})
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		AllowAnonymous *bool `json:"allow_anonymous"`
		Upstreams      map[string]struct {
			Mode         string            `json:"mode"`
			Environments map[string]string `json:"environments"`
			Protected    []string          `json:"protected_environments"`
			Action       string            `json:"protected_action"`
		} `json:"upstreams"`
		Approvers map[string]any `json:"approvers"`
	}
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	r := d.Upstreams["render"]
	switch {
	case d.AllowAnonymous == nil || *d.AllowAnonymous:
		t.Error("allow_anonymous not overridden")
	case r.Action != "approve" || strings.Join(r.Protected, ",") != "production,staging":
		t.Errorf("render not overridden: %+v", r)
	case r.Mode != "readwrite" || r.Environments["evm-sim-production"] != "production":
		t.Errorf("render defaults lost in the merge: %+v", r)
	case d.Upstreams["fake"].Mode != "readwrite":
		t.Error("other upstreams lost in the merge")
	case d.Approvers != nil:
		t.Error("null should remove a key")
	}
}

// A run reports every expectation, and a wrong one fails the scenario.
func TestFailingExpectationFails(t *testing.T) {
	res := lab.Run(context.Background(), mustSetup(t, devSetup), mustScenario(t, scenario(`
  - call: {agent: docs-bot, tool: list_services}
    expect: {outcome: denied}
  - call: {agent: docs-bot, tool: list_services}
    expect: {outcome: ok, decision: allow}
`)), lab.Options{})
	if res.Passed || len(res.Steps) != 2 {
		t.Fatalf("want a failed run with both steps: %+v", res)
	}
	s := res.Steps[0]
	if s.Status != lab.StatusFailed || len(s.Checks) != 1 || s.Checks[0].Want != "denied" || s.Checks[0].Got != "ok" {
		t.Errorf("first step: %+v", s)
	}
	if res.Steps[1].Status != lab.StatusPassed {
		t.Errorf("second step: %+v", res.Steps[1])
	}
	if c := res.Steps[1].Call; c == nil || c.Event == nil || c.Event.Seq != 2 {
		t.Errorf("call should carry its sealed audit event: %+v", c)
	}
}

func TestStepErrors(t *testing.T) {
	res := lab.Run(context.Background(), mustSetup(t, devSetup), mustScenario(t, scenario(`
  - call: {agent: nobody, tool: list_services}
  - approve: {by: bob@example.com}
  - revoke: {agent: nobody}
  - tamper: {seq: 99, delete: true}
`)), lab.Options{})
	if res.Passed {
		t.Fatal("errors must fail the run")
	}
	for i, want := range []string{"not an agent in the setup", "no call is waiting", "not an agent in the setup", "no sealed audit event with seq 99"} {
		if s := res.Steps[i]; s.Status != lab.StatusError || !strings.Contains(s.Error, want) {
			t.Errorf("step %d: %+v, want error %q", i+1, s, want)
		}
	}
}

func TestOnStepStreamsResults(t *testing.T) {
	var got []string
	res := lab.Run(context.Background(), mustSetup(t, devSetup), mustScenario(t, scenario(`
  - {name: first, call: {tool: list_services}}
  - {name: second, verifyAudit: {}}
`)), lab.Options{OnStep: func(s lab.StepResult) { got = append(got, s.Name) }})
	if !res.Passed || strings.Join(got, ",") != "first,second" {
		t.Fatalf("streamed %v; result %+v", got, res)
	}
}

// Sandboxes are isolated: runs in parallel each see only their own calls.
func TestParallelRunsAreIsolated(t *testing.T) {
	sc := mustScenario(t, scenario(`
  - call: {agent: deploy-bot, tool: trigger_deploy, args: {serviceId: srv-sim-staging-api}}
    expect: {outcome: ok}
  - verifyAudit: {}
    expect: {auditOk: true}
`))
	var wg sync.WaitGroup
	results := make([]*lab.Result, 4)
	for i := range results {
		wg.Go(func() { results[i] = lab.Run(context.Background(), mustSetup(t, devSetup), sc, lab.Options{}) })
	}
	wg.Wait()
	for i, r := range results {
		if !r.Passed || r.Steps[1].Audit.Sealed != 1 {
			t.Errorf("run %d: passed=%v sealed=%d %s", i, r.Passed, r.Steps[1].Audit.Sealed, r.Error)
		}
	}
}

func TestBadSetupIsAnError(t *testing.T) {
	s := mustSetup(t, devSetup)
	s.Upstream.Kind = "nope"
	res := lab.Run(context.Background(), s, mustScenario(t, scenario("  - verifyAudit: {}\n")), lab.Options{})
	if res.Passed || !strings.Contains(res.Error, "upstream.kind") {
		t.Fatalf("%+v", res)
	}
}

// Every scenario in the repository passes: they're regression tests.
func TestRepoScenarios(t *testing.T) {
	files, err := lab.FindScenarios([]string{"../../scenarios"})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatalf("found only %d scenarios", len(files))
	}
	for _, f := range files {
		t.Run(f, func(t *testing.T) {
			t.Parallel()
			l, err := lab.LoadScenarioFile(f)
			if err != nil {
				t.Fatal(err)
			}
			res := lab.Run(context.Background(), l.Setup, l.Scenario, lab.Options{})
			if !res.Passed {
				t.Fatalf("%s", res.MarshalIndent())
			}
		})
	}
}

// The setups that use a listed server name one that scenarios/servers.yaml,
// which make lab starts with, has. Nothing connects to it here: that would
// download it.
func TestRepoServersCoverRepoSetups(t *testing.T) {
	servers, err := lab.LoadServers("../../scenarios/servers.yaml")
	if err != nil {
		t.Fatal(err)
	}
	setups, bad, err := (&lab.Workspace{Dir: "../../scenarios"}).Setups()
	if err != nil || len(bad) > 0 {
		t.Fatal(err, bad)
	}
	used := 0
	for _, s := range setups {
		if s.Setup.Upstream.Kind != lab.UpstreamServer {
			continue
		}
		used++
		if err := servers.Check(s.Setup.Upstream); err != nil {
			t.Errorf("%s: %v", s.File, err)
		}
		if w := s.Setup.Warnings(); len(w) > 0 {
			t.Errorf("%s: %q", s.File, w)
		}
	}
	if used == 0 {
		t.Error("no setup uses a listed server")
	}
}

// A call that waits for a human doesn't hold its step until the approval
// times out unless the step expects how it ends.
func TestWaitingCallWithoutExpectationsReturnsAtOnce(t *testing.T) {
	setup := mustSetup(t, devSetup+"policy:\n  data:\n    upstreams:\n      render: {protected_action: approve}\n")
	res := lab.Run(context.Background(), setup, mustScenario(t, scenario(`
  - call: {agent: deploy-bot, tool: trigger_deploy, args: {serviceId: srv-sim-prod-api}}
`)), lab.Options{})
	if !res.Passed || res.DurationMS > 10_000 {
		t.Fatalf("passed=%v in %dms", res.Passed, res.DurationMS)
	}
	if c := res.Steps[0].Call; c == nil || !c.Waiting || c.ApprovalID == "" {
		t.Fatalf("want a waiting call with its approval ID: %+v", c)
	}
}

const approvalSetup = devSetup + "policy:\n  data:\n    upstreams:\n      render: {protected_action: approve}\n"

// A person decides in the console: refused people are told why and the run
// keeps waiting; an approver's decision is taken.
func TestHumanStep(t *testing.T) {
	inbox := lab.NewHumanInbox()
	ctx := context.Background()
	if _, err := inbox.Decide(ctx, lab.Decision{Approve: true, By: "bob@example.com"}); !errors.Is(err, lab.ErrNothingToDecide) {
		t.Fatalf("nothing pending: %v", err)
	}
	var prompts []lab.HumanPrompt
	done := make(chan *lab.Result, 1)
	go func() {
		done <- lab.Run(ctx, mustSetup(t, approvalSetup), mustScenario(t, scenario(`
  - name: prod deploy
    call: {agent: deploy-bot, tool: trigger_deploy, args: {serviceId: srv-sim-prod-api}}
    expect: {waits: true}
  - human: {prompt: "Approve the release?"}
    expect: {outcome: ok, approver: bob@example.com}
`)), lab.Options{Human: inbox, OnHuman: func(p lab.HumanPrompt) { prompts = append(prompts, p) }})
	}()
	var p *lab.HumanPrompt
	for range 200 {
		if p = inbox.Pending(); p != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if p == nil || p.Prompt != "Approve the release?" || p.Call != "prod deploy" || p.Approval.Tool != "trigger_deploy" || p.Approval.OnBehalfOf != "alice" {
		t.Fatalf("prompt: %+v", p)
	}
	for by, want := range map[string]string{"mallory@example.net": "is not an approver", "alice@example.com": "two-person rule"} {
		r, err := inbox.Decide(ctx, lab.Decision{Approve: true, By: by})
		if err != nil || r.Accepted || len(r.Refused) == 0 || !strings.Contains(r.Refused[0], want) {
			t.Errorf("%s: %+v %v", by, r, err)
		}
	}
	r, err := inbox.Decide(ctx, lab.Decision{Approve: true, By: "bob@example.com", Comment: "ship it"})
	if err != nil || !r.Accepted {
		t.Fatalf("bob: %+v %v", r, err)
	}
	res := <-done
	if !res.Passed || len(prompts) != 1 {
		t.Fatalf("run: %s", res.MarshalIndent())
	}
	if s := res.Steps[1]; len(s.Refused) != 2 || s.Call == nil || s.Call.Approver != "bob@example.com" {
		t.Errorf("human step: %+v", s)
	}
	if inbox.Pending() != nil {
		t.Error("the prompt should close once decided")
	}
}

// From the command line (no inbox), a human step is an error, not a hang.
func TestHumanStepNeedsTheConsole(t *testing.T) {
	res := lab.Run(context.Background(), mustSetup(t, approvalSetup), mustScenario(t, scenario(`
  - call: {agent: deploy-bot, tool: trigger_deploy, args: {serviceId: srv-sim-prod-api}}
  - human: {}
`)), lab.Options{})
	if res.Passed || !strings.Contains(res.Steps[1].Error, "lab console") {
		t.Fatalf("%s", res.MarshalIndent())
	}
}

// Null removes a setting, and "*" scopes are real: neither is a mistake.
func TestValidSettingsStayValid(t *testing.T) {
	mustSetup(t, devSetup+`  - {name: x, scopes: ["*", "render:*"], ttl: 24h}
policy: {data: {default_mode: null, upstreams: {render: {mode: null, protected_environments: []}}, approvers: {render: ["@example.com"]}}}
`)
}

func TestSetupWarnings(t *testing.T) {
	if w := mustSetup(t, devSetup+"  - {name: x, scopes: [\"*\"]}\n").Warnings(); len(w) != 0 {
		t.Errorf("a sound setup: %q", w)
	}
	w := mustSetup(t, strings.Replace(devSetup, "render-sim", "fake", 1)).Warnings()
	if len(w) != 2 || !strings.Contains(w[0], `docs-bot: scope "render:read" has no effect here: this setup's upstream is "fake"`) {
		t.Errorf("scopes for another upstream: %q", w)
	}
}

func TestCheckAgents(t *testing.T) {
	setup := mustSetup(t, devSetup)
	ok := mustScenario(t, scenario("  - call: {tool: x}\n  - call: {agent: docs-bot, tool: x}\n  - revoke: {agent: deploy-bot}\n"))
	if err := ok.CheckAgents(setup); err != nil {
		t.Error(err)
	}
	err := mustScenario(t, scenario("  - {name: go, call: {agent: ghost, tool: x}}\n  - revoke: {agent: ghoul}\n")).CheckAgents(setup)
	if err == nil || !strings.Contains(err.Error(), `steps[0] (go): agent "ghost" is not in setup "dev"`) || !strings.Contains(err.Error(), "ghoul") {
		t.Error(err)
	}
}

// Stopping a run (Ctrl-C, or the lab's time limit) ends it at once, even
// while a step waits to see how an approval turns out.
func TestStoppingARunThatWaitsForApproval(t *testing.T) {
	setup := mustSetup(t, devSetup+"policy:\n  data:\n    upstreams:\n      render: {protected_action: approve}\n")
	for name, tc := range map[string]struct {
		stop func(context.Context) (context.Context, context.CancelFunc)
		want string
	}{
		"stopped": {func(c context.Context) (context.Context, context.CancelFunc) { return context.WithCancel(c) }, "stopped"},
		"too long": {func(c context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(c, 3*time.Second)
		}, "took too long"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := tc.stop(t.Context())
			defer cancel()
			if name == "stopped" {
				time.AfterFunc(2*time.Second, cancel)
			}
			res := lab.Run(ctx, setup, mustScenario(t, scenario(`
  - call: {agent: deploy-bot, tool: trigger_deploy, args: {serviceId: srv-sim-prod-api}}
    expect: {outcome: denied}
  - verifyAudit: {}
`)), lab.Options{})
			if res.Passed || !strings.Contains(res.Error, tc.want) || res.DurationMS > 8_000 {
				t.Errorf("passed=%v error=%q in %dms", res.Passed, res.Error, res.DurationMS)
			}
			if len(res.Steps) != 1 || res.Steps[0].Status != lab.StatusError {
				t.Errorf("steps: %+v", res.Steps)
			}
		})
	}
}

// ifWaiting: the same scenario works whether or not policy holds the call.
func TestHumanStepIfWaiting(t *testing.T) {
	steps := func(service string) *lab.Scenario {
		return mustScenario(t, scenario(`
  - call: {agent: deploy-bot, tool: trigger_deploy, args: {serviceId: `+service+`}}
  - human: {ifWaiting: true}
`))
	}
	res := lab.Run(t.Context(), mustSetup(t, approvalSetup), steps("srv-sim-staging-api"), lab.Options{})
	if !res.Passed || len(res.Steps) != 2 || res.Steps[0].Call.Outcome != "ok" || res.Steps[1].Call != nil {
		t.Errorf("nothing waits: %s", res.MarshalIndent())
	}
	res = lab.Run(t.Context(), mustSetup(t, approvalSetup), steps("srv-sim-prod-api"), lab.Options{})
	if res.Passed || !strings.Contains(res.Steps[1].Error, "lab console") {
		t.Errorf("a waiting call still needs a person: %s", res.MarshalIndent())
	}
}

// A person can't decide an approval that has run out, so the step ends with
// it and shows how the call ended.
func TestHumanStepEndsWithItsApproval(t *testing.T) {
	setup := mustSetup(t, devSetup+"policy:\n  data:\n    upstreams:\n      render: {protected_action: approve, approval_timeout_seconds: 1}\n")
	for expect, want := range map[string]string{"": lab.StatusError, "\n    expect: {outcome: denied}": lab.StatusPassed} {
		res := lab.Run(t.Context(), setup, mustScenario(t, scenario(`
  - call: {agent: deploy-bot, tool: trigger_deploy, args: {serviceId: srv-sim-prod-api}}
  - human: {}`+expect+"\n")), lab.Options{Human: lab.NewHumanInbox()})
		if s := res.Steps[1]; s.Status != want || s.Call == nil || s.Call.Outcome != "denied" || res.DurationMS > 10_000 {
			t.Errorf("expect %q: %s", expect, res.MarshalIndent())
		}
	}
}
