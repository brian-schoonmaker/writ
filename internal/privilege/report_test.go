package privilege_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brian-schoonmaker/writ/internal/audit"
	"github.com/brian-schoonmaker/writ/internal/identity"
	"github.com/brian-schoonmaker/writ/internal/privilege"
)

var (
	until = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	since = until.Add(-14 * 24 * time.Hour)
	day   = 24 * time.Hour
)

func tok(id, agent, issuedBy string, scopes ...string) identity.Record {
	return identity.Record{ID: id, Agent: agent, Scopes: scopes, IssuedBy: issuedBy, Issued: until.Add(-3 * day), Expires: until.Add(day)}
}

func ev(agent, tool, class string, outcome audit.Outcome, errText string) audit.Event {
	return audit.Event{Upstream: "render", Agent: agent, Tool: tool, Class: class, Outcome: outcome, Error: errText, Time: until.Add(-day)}
}

func find(t *testing.T, r privilege.Report, agent string) privilege.Agent {
	t.Helper()
	for _, a := range r.Agents {
		if a.Agent == agent {
			return a
		}
	}
	t.Fatalf("no agent %q in %+v", agent, r.Agents)
	return privilege.Agent{}
}

func TestVerdicts(t *testing.T) {
	tokens := []identity.Record{
		tok("tok_over", "over-bot", "admin", "render:destructive"),
		tok("tok_right", "right-bot", "admin", "render:read"),
		tok("tok_idle", "idle-bot", "admin", "render:write"),
		tok("tok_star", "star-bot", "admin", "*"),
		tok("tok_k8s", "deploy-agent@writ-demo", "token-exchange", "render:destructive"),
		tok("tok_ro", "readonly-agent@writ-demo", "token-exchange", "render:read"),
	}
	events := []audit.Event{
		ev("over-bot", "list_services", "read", audit.OK, ""),
		ev("over-bot", "get_service", "read", audit.OK, ""),
		ev("right-bot", "list_services", "read", audit.OK, ""),
		ev("star-bot", "update_env_vars", "write", audit.OK, ""),
		ev("deploy-agent@writ-demo", "list_deploys", "read", audit.OK, ""),
		// Denied for lack of scope: doesn't count as use, and flags a review.
		ev("readonly-agent@writ-demo", "trigger_deploy", "destructive", audit.Denied, `agent "readonly-agent@writ-demo"'s token doesn't allow destructive tools on "render"`),
		ev("", "list_services", "read", audit.OK, ""),
		{Upstream: "files", Agent: "over-bot", Tool: "write_file", Class: "write", Outcome: audit.OK, Time: until.Add(-day)},            // other upstream
		{Upstream: "render", Agent: "over-bot", Tool: "trigger_deploy", Class: "destructive", Outcome: audit.OK, Time: since.Add(-day)}, // before the window
	}
	r := privilege.Analyze("render", events, tokens, since, until)

	if r.Calls != 7 || r.Anonymous != 1 {
		t.Fatalf("calls %d anonymous %d", r.Calls, r.Anonymous)
	}
	over := find(t, r, "over-bot")
	if over.Verdict != "over-privileged" || over.Granted != "destructive" || over.Used != "read" || over.Calls != 2 {
		t.Fatalf("over-bot: %+v", over)
	}
	if s := over.Suggestion[0]; !strings.Contains(s.Summary, "used only read tools in 14 days (2 calls)") ||
		s.Command != "writ token issue -agent over-bot -scope render:read   # then revoke: tok_over" {
		t.Errorf("over-bot suggestion: %+v", s)
	}
	if a := find(t, r, "right-bot"); a.Verdict != "right-sized" || len(a.Suggestion) != 0 {
		t.Errorf("right-bot: %+v", a)
	} else if !slices.Equal(a.ToolScopes, []string{"render/list_services"}) {
		t.Errorf("right-bot could have only the tools it used: %v", a.ToolScopes)
	}
	if a := find(t, r, "idle-bot"); a.Verdict != "unused" || a.Suggestion[0].Command != "writ token revoke tok_idle" {
		t.Errorf("idle-bot: %+v", a)
	}
	if a := find(t, r, "star-bot"); a.Verdict != "over-privileged" || a.Granted != "destructive" || !strings.Contains(a.Suggestion[0].Command, "-scope render:write") {
		t.Errorf("star-bot (\"*\" counts as destructive): %+v", a)
	}
	k := find(t, r, "deploy-agent@writ-demo")
	if k.Verdict != "over-privileged" || k.Kubernetes == nil || k.Kubernetes.ServiceAccount != "deploy-agent" ||
		!strings.Contains(k.Suggestion[0].Patch, "serviceAccount: deploy-agent") || !strings.Contains(k.Suggestion[0].Patch, `scopes: ["render:read"]`) {
		t.Errorf("deploy-agent (Kubernetes grant patch): %+v", k)
	}
	if a := find(t, r, "readonly-agent@writ-demo"); a.Verdict != "needs-review" || a.DeniedByScope != 1 || !strings.Contains(a.Suggestion[0].Summary, "won't suggest more access") {
		t.Errorf("readonly-agent: %+v", a)
	}
	// Order: most actionable first.
	if r.Agents[0].Verdict != "over-privileged" || r.Agents[len(r.Agents)-1].Verdict != "right-sized" {
		t.Errorf("order: %v", verdicts(r))
	}
	// Policy: anonymous calls; render had a write, so no read-only suggestion.
	if len(r.Policy) != 1 || !strings.Contains(r.Policy[0].Patch, `"allow_anonymous": false`) {
		t.Errorf("policy: %+v", r.Policy)
	}
}

func TestReadOnlySuggestion(t *testing.T) {
	r := privilege.Analyze("render", []audit.Event{ev("a", "list_services", "read", audit.OK, ""), ev("a", "trigger_deploy", "destructive", audit.Denied, "protected")},
		[]identity.Record{tok("t", "a", "admin", "render:read")}, since, until)
	if len(r.Policy) != 1 || !strings.Contains(r.Policy[0].Patch, `"mode": "readonly"`) {
		t.Fatalf("a denied write doesn't count as writing: %+v", r.Policy)
	}
}

// Only access an agent still holds counts, so following a suggestion
// (reissue narrower, revoke the old token) clears it.
func TestOnlyCurrentAccessCounts(t *testing.T) {
	expired := tok("t_old", "a", "admin", "render:destructive")
	expired.Expires = until.Add(-day)
	revoked := tok("t_rev", "b", "admin", "render:destructive")
	at := until.Add(-time.Hour)
	revoked.Revoked = &at
	narrowed := tok("t_new", "b", "admin", "render:read")
	events := []audit.Event{ev("a", "list_services", "read", audit.OK, ""), ev("b", "list_services", "read", audit.OK, "")}
	r := privilege.Analyze("render", events, []identity.Record{expired, revoked, narrowed}, since, until)
	if a := find(t, r, "a"); a.Verdict != "inactive" || len(a.Suggestion) != 0 {
		t.Errorf("a (token expired): %+v", a)
	}
	if b := find(t, r, "b"); b.Verdict != "right-sized" || b.Granted != "read" || len(b.Tokens) != 1 {
		t.Errorf("b (revoked destructive, holds read): %+v", b)
	}
}

// A workload's exchanged tokens expire within minutes, but its grant stays:
// the report still sees what the grant allows.
func TestKubernetesGrantCountsAfterTokensExpire(t *testing.T) {
	k := tok("t_k8s", "deploy-agent@writ-demo", "token-exchange", "render:destructive")
	k.Issued, k.Expires = until.Add(-2*day), until.Add(-2*day+15*time.Minute)
	old := tok("t_k8s_old", "deploy-agent@writ-demo", "token-exchange", "render:destructive")
	old.Issued, old.Expires = since.Add(-day), since.Add(-day+15*time.Minute) // before the window
	r := privilege.Analyze("render", []audit.Event{ev("deploy-agent@writ-demo", "list_services", "read", audit.OK, "")}, []identity.Record{k, old}, since, until)
	if a := find(t, r, "deploy-agent@writ-demo"); a.Verdict != "over-privileged" || len(a.Tokens) != 1 {
		t.Errorf("%+v", a)
	}
}

// The suggested grant names the person the current one does, whatever order the
// tokens come in.
func TestNarrowingAGrantKeepsWhomTheWorkloadActsFor(t *testing.T) {
	before := tok("t_before", "deploy-agent@writ-demo", "token-exchange", "render:destructive")
	now := tok("t_now", "deploy-agent@writ-demo", "token-exchange", "render:destructive")
	now.OnBehalfOf, now.Issued = "alice", before.Issued.Add(time.Hour)
	for _, tokens := range [][]identity.Record{{before, now}, {now, before}} {
		r := privilege.Analyze("render", []audit.Event{ev("deploy-agent@writ-demo", "list_services", "read", audit.OK, "")}, tokens, since, until)
		if p := find(t, r, "deploy-agent@writ-demo").Suggestion[0].Patch; !strings.Contains(p, "\n    onBehalfOf: alice\n") {
			t.Errorf("patch:\n%s", p)
		}
	}
}

func verdicts(r privilege.Report) []string {
	var v []string
	for _, a := range r.Agents {
		v = append(v, a.Agent+"="+a.Verdict)
	}
	return v
}

// A replacement token must name the same person: the two-person rule depends
// on whom the agent acts for.
func TestNarrowingKeepsWhomTheAgentActsFor(t *testing.T) {
	with := func(r identity.Record, person, task string) identity.Record {
		r.OnBehalfOf, r.Task = person, task
		return r
	}
	tokens := []identity.Record{
		with(tok("t1", "a", "admin", "render:destructive"), "alice", "ship v2"),
		with(tok("t2", "b", "admin", "render:destructive"), "alice", "one"),
		with(tok("t3", "b", "admin", "render:destructive"), "alice", "two"),
		with(tok("t4", "b", "admin", "render:destructive"), "carol", "it's fine; $(rm x)"),
	}
	events := []audit.Event{ev("a", "list_services", "read", audit.OK, ""), ev("b", "list_services", "read", audit.OK, "")}
	r := privilege.Analyze("render", events, tokens, since, until)
	for agent, want := range map[string]string{
		"a": "writ token issue -agent a -for alice -task 'ship v2' -scope render:read   # then revoke: t1",
		"b": "writ token issue -agent b -for alice -scope render:read\n" + // two tasks: neither is right for both
			`writ token issue -agent b -for carol -task 'it'\''s fine; $(rm x)' -scope render:read   # then revoke: t2 t3 t4`,
	} {
		if got := find(t, r, agent).Suggestion[0].Command; got != want {
			t.Errorf("%s:\n got %s\nwant %s", agent, got, want)
		}
	}
}

// Suggestions only ever narrow: they keep a token's environments, and don't
// trade a scope for a tool for one for its class.
func TestNarrowingToolsAndEnvironments(t *testing.T) {
	for name, tc := range map[string]struct {
		scopes   []string
		used     map[string]string // tool -> class
		granted  string
		verdict  string
		narrower string
		byTool   string
	}{
		"a class in one environment": {[]string{"render:destructive@staging"}, map[string]string{"list_logs": "read"},
			"destructive (only staging)", "over-privileged", "render:read@staging", "render/list_logs@staging"},
		"a tool never used": {[]string{"render/list_logs@staging", "render/get_metrics"}, map[string]string{"list_logs": "read"},
			"2 tools", "over-privileged", "render/list_logs@staging", ""},
		"every tool used": {[]string{"render/list_logs@staging", "render/trigger_deploy@staging"}, map[string]string{"list_logs": "read", "trigger_deploy": "destructive"},
			"2 tools (only staging)", "right-sized", "", ""},
		"a class never needed next to a tool": {[]string{"render:read", "render/trigger_deploy"}, map[string]string{"trigger_deploy": "destructive"},
			"read, 1 tool", "over-privileged", "render/trigger_deploy", "render/trigger_deploy"},
		"both needed": {[]string{"render:read", "render/trigger_deploy@staging"}, map[string]string{"list_logs": "read", "trigger_deploy": "destructive"},
			"read, 1 tool", "right-sized", "", "render/list_logs render/trigger_deploy@staging"},
		"a scope inside another": {[]string{"render:read@staging", "render:read"}, map[string]string{"list_logs": "read"},
			"read", "right-sized", "", "render/list_logs"},
		"different classes in two environments": {[]string{"render:destructive@staging", "render:read@production"}, map[string]string{"list_logs": "read", "get_metrics": "read"},
			"destructive (only production, staging)", "over-privileged", "render:read@production,render:read@staging",
			"render/get_metrics@production render/get_metrics@staging render/list_logs@production render/list_logs@staging"},
	} {
		t.Run(name, func(t *testing.T) {
			var events []audit.Event
			for tool, class := range tc.used {
				events = append(events, ev("a", tool, class, audit.OK, ""))
			}
			a := find(t, privilege.Analyze("render", events, []identity.Record{tok("t", "a", "admin", tc.scopes...)}, since, until), "a")
			if a.Granted != tc.granted || a.Verdict != tc.verdict || strings.Join(a.ToolScopes, " ") != tc.byTool {
				t.Errorf("granted %q, %s, by tool %v", a.Granted, a.Verdict, a.ToolScopes)
			}
			switch {
			case tc.narrower == "" && len(a.Suggestion) > 0:
				t.Errorf("suggested %+v", a.Suggestion)
			case tc.narrower != "" && (len(a.Suggestion) != 1 || !strings.Contains(a.Suggestion[0].Command, " -scope "+tc.narrower+"   #")):
				t.Errorf("want %s, suggested %+v", tc.narrower, a.Suggestion)
			}
		})
	}
}
