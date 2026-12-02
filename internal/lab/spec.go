// Package lab runs scenarios: scripted agent sessions against a Writ
// gateway built from a declared setup, with expectations checked at every
// step.
//
// A Setup declares a gateway: its upstream, its policy (Writ's Rego plus
// settings overrides), its agents, and its approval settings. A Scenario is
// a list of steps (calls, approvals, audit checks) with what each should
// produce. Both are YAML files with an apiVersion, so they can be versioned,
// reviewed, and run in CI (`writ scenario run`), and the lab's API and web
// console create, edit, and run the same files.
//
// Every run gets its own sandbox: a real gateway (identity, policy,
// approvals, the hash-chained audit log, tracing) wired exactly like
// `writ serve`, in front of an in-process upstream, in a temporary
// directory. Runs never touch the repository's policy or a running server,
// and they can run side by side.
package lab

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// APIVersion is the version of the setup and scenario file format.
const APIVersion = "writ.dev/v1alpha1"

// Kinds of file.
const (
	KindSetup    = "Setup"
	KindScenario = "Scenario"
)

// Upstream kinds a sandbox can run in-process.
const (
	// UpstreamRenderSim is the offline Render simulator, with Render's tool
	// profile and resource resolver: the same as -upstream-preset render.
	UpstreamRenderSim = "render-sim"
	// UpstreamFake is the generic fake server (read, write, destructive, and
	// unannotated tools).
	UpstreamFake = "fake"
)

// Setup declares one gateway configuration.
type Setup struct {
	APIVersion  string `json:"apiVersion"`
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`

	Upstream  UpstreamSpec  `json:"upstream"`
	Policy    PolicySpec    `json:"policy,omitzero"`
	Agents    []AgentSpec   `json:"agents,omitempty"`
	Approvals ApprovalsSpec `json:"approvals,omitzero"`
}

// UpstreamSpec picks the upstream the gateway fronts.
type UpstreamSpec struct {
	// Kind is render-sim or fake.
	Kind string `json:"kind"`
}

// PolicySpec is Writ's Rego (embedded) with settings changed.
type PolicySpec struct {
	// Data is merged into Writ's default settings (policies/writ/data.json):
	// objects merge key by key, anything else replaces.
	Data map[string]any `json:"data,omitempty"`
}

// AgentSpec is an agent the scenario can act as, with a token issued at the
// start of the run.
type AgentSpec struct {
	Name       string   `json:"name"`
	OnBehalfOf string   `json:"onBehalfOf,omitempty"`
	Task       string   `json:"task,omitempty"`
	Scopes     []string `json:"scopes"`
	// TTL is the token's lifetime (default 15m).
	TTL Duration `json:"ttl,omitzero"`
}

// ApprovalsSpec configures waiting for humans.
type ApprovalsSpec struct {
	// Timeout is how long a call waits when policy doesn't say (default 2m).
	Timeout Duration `json:"timeout,omitzero"`
	// MaxTimeout caps any wait (default 1h). Scenarios that test timeouts
	// set it low.
	MaxTimeout Duration `json:"maxTimeout,omitzero"`
}

// Scenario is a list of steps against one setup.
type Scenario struct {
	APIVersion  string `json:"apiVersion"`
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Setup names the setup file (relative to the scenario file) or, when
	// loaded through the API, a setup by name.
	Setup string `json:"setup"`
	Steps []Step `json:"steps"`
}

// Step is one action and what it should produce. Exactly one action is set.
type Step struct {
	// Name labels the step in results; approve and deny refer to call steps
	// by name.
	Name string `json:"name,omitempty"`

	Call        *CallAction   `json:"call,omitempty"`
	Approve     *DecideAction `json:"approve,omitempty"`
	Deny        *DecideAction `json:"deny,omitempty"`
	Revoke      *RevokeAction `json:"revoke,omitempty"`
	VerifyAudit *struct{}     `json:"verifyAudit,omitempty"`
	Tamper      *TamperAction `json:"tamper,omitempty"`
	Wait        *Duration     `json:"wait,omitempty"`
	Human       *HumanAction  `json:"human,omitempty"`

	Expect Expect `json:"expect,omitzero"`
}

// CallAction calls a tool through the gateway as an agent.
type CallAction struct {
	// Agent is a setup agent's name; empty calls without a token.
	Agent string         `json:"agent,omitempty"`
	Tool  string         `json:"tool"`
	Args  map[string]any `json:"args,omitempty"`
}

// DecideAction approves or denies the approval a call step is waiting on,
// as a signed-in person. The approver policy applies, as on the approvals
// site (e.g. no approving your own request).
type DecideAction struct {
	// Step is the waiting call step's name (default: the latest waiting call).
	Step    string `json:"step,omitempty"`
	By      string `json:"by"`
	Comment string `json:"comment,omitempty"`
}

// HumanAction pauses the run until a person decides the waiting call in
// the lab console (approve or deny, signed in as someone), with the
// approver policy applied: a refused person can't decide, and the run keeps
// waiting for someone who can. Only runs in the lab can have human steps.
type HumanAction struct {
	// Step is the waiting call step's name (default: the latest waiting call).
	Step string `json:"step,omitempty"`
	// Prompt is shown to the person deciding.
	Prompt string `json:"prompt,omitempty"`
	// Timeout ends the wait as a step error (default 10m).
	Timeout Duration `json:"timeout,omitzero"`
}

// RevokeAction revokes an agent's token; later calls as it are rejected.
type RevokeAction struct {
	Agent string `json:"agent"`
}

// TamperAction edits a sealed audit event directly in the audit file, the
// way someone with access to the file could.
type TamperAction struct {
	// Seq is the event's place in the hash chain.
	Seq int64 `json:"seq"`
	// Set changes columns, e.g. {"approver": "mallory@example.net"}.
	Set map[string]string `json:"set,omitempty"`
	// Delete removes the event instead.
	Delete bool `json:"delete,omitempty"`
}

// Expect is what a step should produce. Unset fields aren't checked.
type Expect struct {
	// For call steps (and, for approve/deny, the call they decide):
	// Outcome is the audit outcome: ok, denied, tool_error, protocol_error,
	// unavailable, unauthorized; or "rejected" when the gateway refused the
	// token before any call (HTTP 401/403).
	Outcome string `json:"outcome,omitempty"`
	// Decision is the policy's: allow, deny, or approve (needs a human).
	Decision string `json:"decision,omitempty"`
	// Waits, when true, means the call should stop and wait for a human.
	// A call that waits completes its step once the approval request
	// exists, unless the step expects how the call ends (outcome,
	// textContains, approver, or waits: false); then the step waits until
	// the call finishes (decided, or timed out).
	Waits *bool `json:"waits,omitempty"`
	// TextContains must appear in the tool's result or Writ's refusal.
	TextContains string `json:"textContains,omitempty"`
	// Approver is who resolved the call's approval.
	Approver string `json:"approver,omitempty"`

	// For approve/deny: Refused means the approver policy should refuse the
	// person, with RefusedContains in its reasons.
	Refused         *bool  `json:"refused,omitempty"`
	RefusedContains string `json:"refusedContains,omitempty"`

	// For verifyAudit: AuditOK is whether verification passes, and
	// Problem is a problem kind it should report (changed, missing,
	// signature, truncated).
	AuditOK *bool  `json:"auditOk,omitempty"`
	Problem string `json:"problem,omitempty"`
}

// Duration is a time.Duration written as "90s" or "2m" in files.
type Duration struct{ time.Duration }

// MarshalJSON implements json.Marshaler.
func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(d.String()) }

// UnmarshalJSON implements json.Unmarshaler.
func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("duration: want a string like \"30s\": %w", err)
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return err
	}
	if v < 0 {
		return fmt.Errorf("duration %q is negative", s)
	}
	d.Duration = v
	return nil
}

var nameRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,62}[a-z0-9])?$`)

// Validate reports every problem with the setup.
func (s *Setup) Validate() error {
	var errs []error
	errs = append(errs, header(s.APIVersion, s.Kind, KindSetup, s.Name)...)
	switch s.Upstream.Kind {
	case UpstreamRenderSim, UpstreamFake:
	case "":
		errs = append(errs, errors.New("upstream.kind is required (render-sim or fake)"))
	default:
		errs = append(errs, fmt.Errorf("upstream.kind %q: want render-sim or fake", s.Upstream.Kind))
	}
	seen := map[string]bool{}
	for i, a := range s.Agents {
		switch {
		case a.Name == "":
			errs = append(errs, fmt.Errorf("agents[%d]: name is required", i))
		case seen[a.Name]:
			errs = append(errs, fmt.Errorf("agents[%d]: duplicate agent %q", i, a.Name))
		}
		seen[a.Name] = true
		if len(a.Scopes) == 0 {
			errs = append(errs, fmt.Errorf("agents[%d] (%s): at least one scope is required, e.g. render:read", i, a.Name))
		}
	}
	return errors.Join(errs...)
}

// Validate reports every problem with the scenario (agents are checked
// against the setup when it runs).
func (s *Scenario) Validate() error {
	var errs []error
	errs = append(errs, header(s.APIVersion, s.Kind, KindScenario, s.Name)...)
	if s.Setup == "" {
		errs = append(errs, errors.New("setup is required"))
	}
	if len(s.Steps) == 0 {
		errs = append(errs, errors.New("at least one step is required"))
	}
	names := map[string]bool{}
	for i, st := range s.Steps {
		where := fmt.Sprintf("steps[%d]", i)
		if st.Name != "" {
			where += " (" + st.Name + ")"
			if names[st.Name] {
				errs = append(errs, fmt.Errorf("%s: duplicate step name", where))
			}
			names[st.Name] = true
		}
		n := 0
		for _, set := range []bool{st.Call != nil, st.Approve != nil, st.Deny != nil, st.Revoke != nil, st.VerifyAudit != nil, st.Tamper != nil, st.Wait != nil, st.Human != nil} {
			if set {
				n++
			}
		}
		if n != 1 {
			errs = append(errs, fmt.Errorf("%s: exactly one of call, approve, deny, revoke, verifyAudit, tamper, wait, human is required (got %d)", where, n))
			continue
		}
		switch {
		case st.Call != nil && st.Call.Tool == "":
			errs = append(errs, fmt.Errorf("%s: call.tool is required", where))
		case st.Approve != nil && st.Approve.By == "", st.Deny != nil && st.Deny.By == "":
			errs = append(errs, fmt.Errorf("%s: by (the approver's email) is required", where))
		case st.Approve != nil && st.Approve.Step != "" && !names[st.Approve.Step], st.Deny != nil && st.Deny.Step != "" && !names[st.Deny.Step]:
			errs = append(errs, fmt.Errorf("%s: no earlier step with that name to decide", where))
		case st.Human != nil && st.Human.Step != "" && !names[st.Human.Step]:
			errs = append(errs, fmt.Errorf("%s: no earlier step with that name to decide", where))
		case st.Revoke != nil && st.Revoke.Agent == "":
			errs = append(errs, fmt.Errorf("%s: revoke.agent is required", where))
		case st.Tamper != nil && st.Tamper.Seq < 1:
			errs = append(errs, fmt.Errorf("%s: tamper.seq must be 1 or more", where))
		case st.Tamper != nil && st.Tamper.Delete == (len(st.Tamper.Set) > 0):
			errs = append(errs, fmt.Errorf("%s: tamper needs exactly one of set or delete", where))
		}
		if st.Tamper != nil {
			for col := range st.Tamper.Set {
				if !tamperable[col] {
					errs = append(errs, fmt.Errorf("%s: tamper.set: unknown column %q", where, col))
				}
			}
		}
		if d := st.Expect.Decision; d != "" && d != "allow" && d != "deny" && d != "approve" {
			errs = append(errs, fmt.Errorf("%s: expect.decision %q: want allow, deny, or approve", where, d))
		}
	}
	return errors.Join(errs...)
}

// tamperable are the audit columns a tamper step may change.
var tamperable = map[string]bool{
	"agent": true, "on_behalf_of": true, "tool": true, "args": true, "outcome": true,
	"error": true, "approver": true, "approval_id": true, "decision_id": true,
}

func header(apiVersion, kind, wantKind, name string) []error {
	var errs []error
	if apiVersion != APIVersion {
		errs = append(errs, fmt.Errorf("apiVersion %q: want %s", apiVersion, APIVersion))
	}
	if kind != wantKind {
		errs = append(errs, fmt.Errorf("kind %q: want %s", kind, wantKind))
	}
	if !nameRE.MatchString(name) {
		errs = append(errs, fmt.Errorf("name %q: want lowercase letters, digits, and dashes", name))
	}
	return errs
}

// stepKind names a step's action.
func (st *Step) kind() string {
	switch {
	case st.Call != nil:
		return "call"
	case st.Approve != nil:
		return "approve"
	case st.Deny != nil:
		return "deny"
	case st.Revoke != nil:
		return "revoke"
	case st.VerifyAudit != nil:
		return "verifyAudit"
	case st.Tamper != nil:
		return "tamper"
	case st.Human != nil:
		return "human"
	default:
		return "wait"
	}
}

// label is how results name a step.
func (st *Step) label(i int) string {
	if st.Name != "" {
		return st.Name
	}
	switch {
	case st.Call != nil:
		who := st.Call.Agent
		if who == "" {
			who = "anonymous"
		}
		return fmt.Sprintf("%s calls %s", who, st.Call.Tool)
	case st.Approve != nil:
		return st.Approve.By + " approves"
	case st.Deny != nil:
		return st.Deny.By + " denies"
	case st.Revoke != nil:
		return "revoke " + st.Revoke.Agent + "'s token"
	case st.VerifyAudit != nil:
		return "verify the audit log"
	case st.Tamper != nil:
		return fmt.Sprintf("tamper with audit event seq %d", st.Tamper.Seq)
	case st.Wait != nil:
		return "wait " + st.Wait.String()
	case st.Human != nil:
		return "a person decides"
	}
	return strings.TrimSpace(fmt.Sprintf("step %d", i+1))
}
