// Package replay asks a policy about calls that agents already made, to show
// what a change to it would do before it's published.
package replay

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/brian-schoonmaker/writ/internal/audit"
	"github.com/brian-schoonmaker/writ/internal/identity"
	"github.com/brian-schoonmaker/writ/internal/policy"
)

// Verdict is what policy says about a call.
type Verdict string

// Verdicts, strictest last.
const (
	Allowed  Verdict = "allowed"
	Approval Verdict = "approval" // a person has to decide
	Denied   Verdict = "denied"
)

func (v Verdict) strictness() int { return slices.Index([]Verdict{Allowed, Approval, Denied}, v) }

// Change is a set of like calls that the policy treats differently from how
// they were treated then.
type Change struct {
	Then Verdict `json:"then"`
	Now  Verdict `json:"now"`
	// Agent is empty for calls without a token.
	Agent      string `json:"agent,omitempty"`
	OnBehalfOf string `json:"onBehalfOf,omitempty"`
	Tool       string `json:"tool"`
	// Reasons are the stricter side's: why the call is stopped now, or why it
	// was then.
	Reasons string `json:"reasons,omitempty"`
	Calls   int    `json:"calls"`
	// Last is the most recent of the calls, and LastID its audit event.
	Last   time.Time `json:"last"`
	LastID int64     `json:"lastId"`
}

// Report is the result of a replay.
type Report struct {
	Revision string    `json:"revision"` // of the policy tried
	Since    time.Time `json:"since"`
	Until    time.Time `json:"until"`
	// Replayed calls were decided again, and Same of them came out the same.
	Replayed int `json:"replayed"`
	Same     int `json:"same"`
	// Changes has the newly stopped calls first, then the most frequent.
	Changes []Change `json:"changes"`
	// Undecided calls never got a policy decision: over a limit, to a held or
	// missing tool, with unusable arguments, or on a gateway without policy.
	Undecided int `json:"undecided"`
	// NoToken calls were made with a token that is no longer on record, so
	// what it granted isn't known.
	NoToken int `json:"noToken"`
	// Incomplete counts replayed calls that the audit log doesn't have all of:
	// arguments it hides or shortens, or a target that wasn't looked up. A
	// rule that reads those may decide them differently.
	Incomplete int `json:"incomplete"`
}

// Engine decides as if it were another time (*policy.OPA).
type Engine interface {
	DecideAt(ctx context.Context, in policy.Input, now time.Time) (policy.Decision, error)
}

// Run asks engine about every call in l since then. tokens are all those the
// gateway issued, since the audit log doesn't say what a token granted.
func Run(ctx context.Context, engine Engine, l audit.Lister, tokens []identity.Record, since, until time.Time) (Report, error) {
	rep := Report{Since: since, Until: until, Changes: []Change{}}
	byID := make(map[string]identity.Record, len(tokens))
	for _, t := range tokens {
		byID[t.ID] = t
	}
	changes := map[Change]*Change{} // by what like calls have in common
	err := audit.Each(ctx, l, since, func(ev audit.Event) error {
		then, ok := verdictThen(ev)
		if !ok {
			rep.Undecided++
			return nil
		}
		in, err := input(ev)
		if err != nil {
			return err
		}
		if ev.TokenID != "" {
			t, ok := byID[ev.TokenID]
			if !ok {
				rep.NoToken++
				return nil
			}
			in.Agent = &policy.Agent{ID: t.Agent, OnBehalfOf: t.OnBehalfOf, Task: t.Task, TokenID: t.ID, Scopes: t.Scopes}
		}
		rep.Replayed++
		if !audit.Complete(ev.Args) || slices.Contains(in.Resources, policy.NotLookedUp) {
			rep.Incomplete++
		}
		d, err := engine.DecideAt(ctx, in, ev.Time)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		now, reasons := verdictNow(d, err)
		if now == then {
			rep.Same++
			return nil
		}
		if then.strictness() > now.strictness() {
			reasons = ev.Error
		}
		key := Change{Then: then, Now: now, Agent: ev.Agent, OnBehalfOf: ev.OnBehalfOf, Tool: ev.Tool, Reasons: reasons}
		c := changes[key]
		if c == nil {
			c = new(Change)
			*c = key
			changes[key] = c
		}
		c.Calls++
		c.Last, c.LastID = ev.Time, ev.ID
		return nil
	})
	if err != nil {
		return Report{}, err
	}
	for _, c := range changes {
		rep.Changes = append(rep.Changes, *c)
	}
	slices.SortFunc(rep.Changes, func(a, b Change) int {
		return cmp.Or(
			b.Now.strictness()-b.Then.strictness()-(a.Now.strictness()-a.Then.strictness()),
			cmp.Compare(a.Then, b.Then),
			b.Calls-a.Calls,
			cmp.Compare(b.LastID, a.LastID))
	})
	return rep, nil
}

// verdictThen is what policy said about a call when it was made, or false if
// it wasn't asked.
func verdictThen(ev audit.Event) (Verdict, bool) {
	switch {
	case ev.DecisionID == "" || ev.Outcome == audit.Unverified:
		return "", false
	// The second is a call nobody could be asked about, e.g. because too many
	// were waiting.
	case ev.ApprovalID != "" || ev.Outcome == audit.Denied && strings.HasPrefix(ev.Error, "approval required"):
		return Approval, true
	case ev.Outcome == audit.Denied:
		return Denied, true
	default:
		return Allowed, true
	}
}

// verdictNow reads a decision as the gateway would: an error is a denial.
func verdictNow(d policy.Decision, err error) (Verdict, string) {
	switch reasons := strings.Join(d.Reasons, "; "); {
	case err != nil:
		return Denied, "the policy could not be evaluated: " + err.Error()
	case d.RequireApproval:
		return Approval, reasons
	case d.Allow:
		return Allowed, ""
	default:
		return Denied, reasons
	}
}

// input is what policy was given about a call, except for the agent.
func input(ev audit.Event) (policy.Input, error) {
	in := policy.Input{
		Upstream: ev.Upstream, Tool: policy.ToolInput{Name: ev.Tool, Class: policy.Class(ev.Class)},
		Args: map[string]any{}, Resources: []policy.Resource{}, Client: ev.Client, Session: ev.Session,
	}
	dec := json.NewDecoder(bytes.NewReader(ev.Args))
	dec.UseNumber() // as the gateway does
	if err := dec.Decode(&in.Args); err != nil {
		return in, err
	}
	if len(ev.Resources) > 0 {
		if err := json.Unmarshal(ev.Resources, &in.Resources); err != nil {
			return in, err
		}
	}
	return in, nil
}
