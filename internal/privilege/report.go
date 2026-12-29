// Package privilege compares what agents are allowed to do with what they
// actually did, from one gateway's audit log and tokens, and suggests the
// narrowest scopes and policy that would still have allowed every call.
//
// It looks at a single gateway, not across several.
package privilege

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/brian-schoonmaker/writ/internal/audit"
	"github.com/brian-schoonmaker/writ/internal/identity"
)

// Scope levels, as in policy: read < write < destructive.
var levels = map[string]int{"read": 1, "write": 2, "destructive": 3}

var names = map[int]string{0: "none", 1: "read", 2: "write", 3: "destructive"}

// Report is the result of Analyze.
type Report struct {
	Upstream string    `json:"upstream"`
	Since    time.Time `json:"since"`
	Until    time.Time `json:"until"`
	Calls    int       `json:"calls"`
	Agents   []Agent   `json:"agents"`
	// Anonymous counts calls without a Writ token.
	Anonymous int `json:"anonymous"`
	// Policy holds suggested policy changes for the upstream.
	Policy []Suggestion `json:"policy"`
}

// Agent is one agent's grants and usage.
type Agent struct {
	Agent string `json:"agent"`
	// Kubernetes is set for agents that got their tokens by exchanging a
	// ServiceAccount token ("<serviceaccount>@<namespace>").
	Kubernetes *ServiceAccount `json:"kubernetes,omitempty"`
	// Granted is the highest level any of its tokens allowed on the
	// upstream; Used the highest level of a call that policy let through.
	Granted string `json:"granted"`
	Used    string `json:"used"`
	// GrantedScopes are the scopes of the tokens considered.
	GrantedScopes []string  `json:"grantedScopes"`
	Tokens        []string  `json:"tokens"`
	Calls         int       `json:"calls"`
	Tools         []string  `json:"tools"`
	Denied        int       `json:"denied"`
	DeniedByScope int       `json:"deniedByScope"`
	LastCall      time.Time `json:"lastCall,omitzero"`
	// Verdict: "right-sized", "over-privileged", "unused", "needs-review"
	// (it was denied calls its scopes didn't allow), or "inactive" (it no
	// longer holds access).
	Verdict    string       `json:"verdict"`
	Suggestion []Suggestion `json:"suggestions"`

	actsFor []actingFor
}

// ServiceAccount identifies a Kubernetes workload.
type ServiceAccount struct {
	Namespace      string `json:"namespace"`
	ServiceAccount string `json:"serviceAccount"`
	// OnBehalfOf is whom its newest token acts for.
	OnBehalfOf string `json:"onBehalfOf,omitempty"`
}

// Suggestion is one recommended change, with something to run or apply.
type Suggestion struct {
	Summary string `json:"summary"`
	// Command or Patch, when there is one.
	Command string `json:"command,omitempty"`
	Patch   string `json:"patch,omitempty"`
}

// Analyze builds the report for upstream from events and tokens between
// since and until.
//
// Granted access is what an agent can still do: its tokens that are neither
// revoked nor expired at until. Kubernetes workloads are the exception:
// their exchanged tokens last minutes, but the grant on the MCPUpstream
// stands, so any token they got in the window counts.
func Analyze(upstream string, events []audit.Event, tokens []identity.Record, since, until time.Time) Report {
	rep := Report{Upstream: upstream, Since: since, Until: until, Agents: []Agent{}, Policy: []Suggestion{}}
	agents := map[string]*Agent{}
	get := func(name string) *Agent {
		a, ok := agents[name]
		if !ok {
			a = &Agent{Agent: name, GrantedScopes: []string{}, Tokens: []string{}, Tools: []string{}}
			agents[name] = a
		}
		return a
	}

	granted := map[string]int{}
	newest := map[string]time.Time{} // when each workload's latest token was issued
	for _, t := range tokens {
		exchanged := t.IssuedBy == "token-exchange"
		usable := t.Revoked == nil && t.Expires.After(until)
		if t.Issued.After(until) || (exchanged && t.Issued.Before(since)) || (!exchanged && !usable) {
			continue
		}
		a := get(t.Agent)
		a.Tokens = append(a.Tokens, t.ID)
		a.addPerson(t)
		a.GrantedScopes = appendNew(a.GrantedScopes, t.Scopes...)
		granted[t.Agent] = max(granted[t.Agent], level(t.Scopes, upstream))
		if exchanged {
			// The grant may have changed; the newest token has what it says now.
			if sa, ns, ok := strings.Cut(t.Agent, "@"); ok && !t.Issued.Before(newest[t.Agent]) {
				a.Kubernetes = &ServiceAccount{Namespace: ns, ServiceAccount: sa, OnBehalfOf: t.OnBehalfOf}
				newest[t.Agent] = t.Issued
			}
		}
	}

	used := map[string]int{}
	upstreamMax := 0
	for _, ev := range events {
		if ev.Outcome == audit.Unverified || ev.Upstream != upstream || ev.Time.Before(since) || ev.Time.After(until) {
			continue
		}
		rep.Calls++
		allowed := ev.Outcome != audit.Denied
		lvl := levels[ev.Class]
		if allowed {
			upstreamMax = max(upstreamMax, lvl)
		}
		if ev.Agent == "" {
			rep.Anonymous++
			continue
		}
		a := get(ev.Agent)
		a.Calls++
		if ev.Time.After(a.LastCall) {
			a.LastCall = ev.Time
		}
		if allowed {
			used[ev.Agent] = max(used[ev.Agent], lvl)
			a.Tools = appendNew(a.Tools, ev.Tool)
		} else {
			a.Denied++
			if strings.Contains(ev.Error, "token doesn't allow") {
				a.DeniedByScope++
			}
		}
	}

	window := humanDays(until.Sub(since))
	for name, a := range agents {
		g, u := granted[name], used[name]
		a.Granted, a.Used = names[g], names[u]
		sort.Strings(a.Tools)
		switch {
		case len(a.Tokens) == 0:
			// Its calls came from tokens it no longer holds: nothing to change.
			a.Verdict = "inactive"
		case a.DeniedByScope > 0:
			a.Verdict = "needs-review"
			a.Suggestion = append(a.Suggestion, Suggestion{Summary: fmt.Sprintf(
				"%s was denied %s its scopes didn't allow. If that work is expected, grant it deliberately; Writ won't suggest more access.",
				name, plural(a.DeniedByScope, "call"))})
		case u == 0:
			a.Verdict = "unused"
			a.Suggestion = append(a.Suggestion, unusedSuggestion(a, upstream, window))
		case u < g:
			a.Verdict = "over-privileged"
			a.Suggestion = append(a.Suggestion, narrowSuggestion(a, upstream, g, u, window))
		default:
			a.Verdict = "right-sized"
		}
		rep.Agents = append(rep.Agents, *a)
	}
	sort.Slice(rep.Agents, func(i, j int) bool {
		vi, vj := verdictOrder[rep.Agents[i].Verdict], verdictOrder[rep.Agents[j].Verdict]
		if vi != vj {
			return vi < vj
		}
		return rep.Agents[i].Agent < rep.Agents[j].Agent
	})

	if rep.Anonymous > 0 {
		rep.Policy = append(rep.Policy, Suggestion{
			Summary: fmt.Sprintf("%s had no Writ token. Require identity so every call is attributable.", plural(rep.Anonymous, "call")),
			Patch:   "policies/writ/data.json:  \"allow_anonymous\": false\nWritPolicy:  spec.allowAnonymous: false",
		})
	}
	if rep.Calls > 0 && upstreamMax < levels["write"] {
		rep.Policy = append(rep.Policy, Suggestion{
			Summary: fmt.Sprintf("No call on %q changed anything in %s. Make the upstream read-only until something needs to write.", upstream, window),
			Patch:   fmt.Sprintf("policies/writ/data.json:  \"upstreams\": {%q: {\"mode\": \"readonly\"}}\nWritPolicy:  spec.upstreams.%s.mode: readonly", upstream, upstream),
		})
	}
	return rep
}

var verdictOrder = map[string]int{"over-privileged": 0, "unused": 1, "needs-review": 2, "right-sized": 3, "inactive": 4}

func narrowSuggestion(a *Agent, upstream string, g, u int, window string) Suggestion {
	scope := upstream + ":" + names[u]
	s := Suggestion{Summary: fmt.Sprintf("%s can use %s tools on %s but used only %s tools in %s (%s). Narrow it to %s.",
		a.Agent, names[g], upstream, names[u], window, plural(a.Calls, "call"), scope)}
	if a.Kubernetes != nil {
		s.Patch = grantPatch(a.Kubernetes, scope)
	} else {
		var issue []string
		for _, f := range a.actsFor {
			cmd := "writ token issue -agent " + a.Agent
			if f.person != "" {
				cmd += " -for " + f.person
			}
			if f.task != "" {
				cmd += " -task " + shellQuote(f.task)
			}
			issue = append(issue, cmd+" -scope "+scope)
		}
		s.Command = strings.Join(issue, "\n") + "   # then revoke: " + strings.Join(a.Tokens, " ")
	}
	return s
}

// actingFor is a person an agent holds tokens for ("" for nobody). task is
// set when all of those tokens share it.
type actingFor struct{ person, task string }

// addPerson records whom a token acts for. A replacement token has to name
// the same person: the two-person rule depends on it.
func (a *Agent) addPerson(t identity.Record) {
	for i := range a.actsFor {
		if a.actsFor[i].person == t.OnBehalfOf {
			if a.actsFor[i].task != t.Task {
				a.actsFor[i].task = ""
			}
			return
		}
	}
	a.actsFor = append(a.actsFor, actingFor{t.OnBehalfOf, t.Task})
}

// shellQuote makes s one word to a POSIX shell.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func unusedSuggestion(a *Agent, upstream, window string) Suggestion {
	s := Suggestion{Summary: fmt.Sprintf("%s holds %s but made no successful calls on %s in %s. Remove its access.",
		a.Agent, strings.Join(a.GrantedScopes, " "), upstream, window)}
	if a.Kubernetes != nil {
		s.Patch = fmt.Sprintf("MCPUpstream %s: remove the serviceAccountGrants entry for %s/%s", upstream, a.Kubernetes.Namespace, a.Kubernetes.ServiceAccount)
	} else {
		s.Command = "writ token revoke " + strings.Join(a.Tokens, " ")
	}
	return s
}

func grantPatch(sa *ServiceAccount, scope string) string {
	person := ""
	if sa.OnBehalfOf != "" {
		person = "\n    onBehalfOf: " + sa.OnBehalfOf
	}
	return fmt.Sprintf("MCPUpstream spec.serviceAccountGrants:\n  - namespace: %s\n    serviceAccount: %s%s\n    scopes: [%q]", sa.Namespace, sa.ServiceAccount, person, scope)
}

// level is the highest level scopes grant on upstream (as policy computes it).
func level(scopes []string, upstream string) int {
	best := 0
	for _, s := range scopes {
		if s == "*" || s == upstream+":*" {
			return 3
		}
		u, c, ok := strings.Cut(s, ":")
		if ok && u == upstream {
			best = max(best, levels[c])
		}
	}
	return best
}

func appendNew(dst []string, vals ...string) []string {
	for _, v := range vals {
		found := false
		for _, d := range dst {
			if d == v {
				found = true
				break
			}
		}
		if !found {
			dst = append(dst, v)
		}
	}
	return dst
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

func humanDays(d time.Duration) string {
	if d >= 48*time.Hour && d%(24*time.Hour) == 0 {
		return fmt.Sprintf("%d days", int(d.Hours()/24))
	}
	return d.Round(time.Minute).String()
}
