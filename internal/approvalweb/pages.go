package approvalweb

import (
	"fmt"
	"html/template"
	"time"

	"github.com/brian-schoonmaker/writ/internal/webui"
)

var pages = template.Must(webui.New("approvals").Funcs(template.FuncMap{
	"clock": func(t time.Time) string { return t.UTC().Format("15:04:05 UTC") },
	"left": func(t time.Time) string {
		d := time.Until(t).Round(time.Second)
		if d <= 0 {
			return "expiring"
		}
		return d.String() + " left"
	},
	"tone": tone,
}).Parse(`
{{define "summary"}}<strong>{{.Tool}}</strong> on {{.Upstream}} <span class="badge {{tone .Status}}">{{.Status}}</span>
<div class="muted">{{if .Agent}}{{.Agent}}{{if .OnBehalfOf}} for {{.OnBehalfOf}}{{end}}{{else}}anonymous caller{{end}} · {{.ID}} · {{clock .Created}}{{if .Approver}} · {{.Status}} by {{.Approver}}{{end}}</div>{{end}}

{{define "list"}}{{template "page-top" .Page}}
<h1>Waiting for approval</h1>
<div class="list">{{range .Pending}}<a class="card" href="/r/{{.ID}}">{{template "summary" .}}<div class="muted">{{left .Expires}}</div></a>
{{else}}<p class="muted">Nothing is waiting. This page refreshes every 5 seconds.</p>{{end}}</div>
{{if .Recent}}<h2>Recent</h2><div class="list">{{range .Recent}}<a class="card" href="/r/{{.ID}}">{{template "summary" .}}</a>{{end}}</div>{{end}}
<p class="muted after">Only requests for upstreams you're an approver for are listed.</p>
{{template "page-bottom" .Page}}{{end}}

{{define "request"}}{{template "page-top" .Page}}{{with .Request}}
<h1>{{.Tool}} on {{.Upstream}} <span class="badge {{tone .Status}}">{{.Status}}</span></h1>
<dl>
<dt>Agent</dt><dd>{{if .Agent}}{{.Agent}}{{else}}anonymous{{end}}</dd>
{{if .OnBehalfOf}}<dt>On behalf of</dt><dd>{{.OnBehalfOf}}</dd>{{end}}
<dt>Tool class</dt><dd>{{.Class}}</dd>
{{if .Namespace}}<dt>Namespace</dt><dd>{{.Namespace}}</dd>{{end}}
<dt>Requested</dt><dd>{{clock .Created}}</dd>
{{if eq .Status "pending"}}<dt>Expires</dt><dd>{{clock .Expires}} ({{left .Expires}})</dd>{{end}}
{{if .Approver}}<dt>Decided by</dt><dd>{{.Approver}}{{if eq .Via "sso"}} (signed in){{else if eq .Via "admin"}} (admin API){{end}} at {{clock .Resolved}}</dd>{{end}}
{{if .Comment}}<dt>Comment</dt><dd>{{.Comment}}</dd>{{end}}
<dt>Request ID</dt><dd>{{.ID}}</dd>
</dl>
<h2>Why it needs approval</h2>
<ul>{{range .Reasons}}<li>{{.}}</li>{{end}}</ul>
{{end}}
{{if .Resources}}<h2>Targets</h2><pre class="block">{{.Resources}}</pre>{{end}}
{{if .Args}}<h2>Arguments</h2><pre class="block">{{.Args}}</pre>{{end}}
{{if .Request.Hidden}}<p class="notice warn">Not shown, because the names look like secrets: {{range $i, $h := .Request.Hidden}}{{if $i}}, {{end}}<code>{{$h}}</code>{{end}}. Approving allows whatever values the agent sent.</p>{{end}}
{{if eq .Request.Status "pending"}}
{{if .Allowed}}<form method="post" action="/r/{{.Request.ID}}">
<input type="hidden" name="csrf" value="{{.Session.CSRF}}">
<label class="field-label" for="comment">Comment (optional, shown to the agent if you deny)</label>
<textarea id="comment" name="comment" maxlength="500"></textarea>
<div class="actions"><button class="primary" name="action" value="approve">Approve</button><button class="danger" name="action" value="deny">Deny</button></div>
</form>
{{else}}<p class="notice warn">You can't decide this request: {{range $i, $r := .Denials}}{{if $i}}; {{end}}{{$r}}{{end}}</p>{{end}}
{{end}}
{{template "page-bottom" .Page}}{{end}}

{{define "dashboard"}}{{template "page-top" .P.Page}}{{with .D}}
<h1>{{.Upstream}}</h1>
<div class="grid">
<div class="card"><div class="muted">Calls, last 24h</div><div class="figure">{{.Calls24h}}</div></div>
<div class="card"><div class="muted">Denied, last 24h</div><div class="figure">{{.Denied24h}}</div></div>
<div class="card"><div class="muted">Approved by a human, 24h</div><div class="figure">{{.Approved24h}}</div></div>
<a class="card" href="/"><div class="muted">Waiting for approval</div><div class="figure">{{.Pending}}</div></a>
</div>
{{if .Held}}<h2>Tools held for review</h2>
<p class="notice warn">The server added or changed these tools. Agents can't use them until an operator accepts them with <code>writ tools accept</code>.</p>
<div class="scroll"><table class="data"><tr><th>Tool</th><th>Status</th><th>Class</th></tr>
{{range .Held}}<tr><td>{{.Name}}</td><td><span class="badge wait">{{.Status}}</span></td><td>{{if and .AcceptedClass (ne .AcceptedClass .Class)}}was {{.AcceptedClass}}, now {{end}}{{.Class}}</td></tr>{{end}}
</table></div>{{end}}
{{with .Credential}}<h2>Upstream credential</h2>
<dl><dt>Source</dt><dd>{{.Source}}</dd><dt>Fingerprint</dt><dd>{{.Fingerprint}}</dd>
{{if not .Expires.IsZero}}<dt>Expires</dt><dd>{{clock .Expires}} ({{left .Expires}})</dd>{{end}}
<dt>Refreshes</dt><dd>{{.Refreshes}}</dd>{{if .LastError}}<dt>Last error</dt><dd>{{.LastError}}</dd>{{end}}</dl>{{end}}
<h2>Least privilege, last 14 days</h2>
{{if .ReportError}}<p class="notice warn">{{.ReportError}}</p>{{end}}
{{with .Report}}{{if .Agents}}<div class="scroll"><table class="data"><tr><th>Agent</th><th>Can</th><th>Used</th><th>Calls</th><th>Denied</th><th>Verdict</th></tr>
{{range .Agents}}<tr><td>{{.Agent}}</td><td>{{.Granted}}</td><td>{{.Used}}</td><td>{{.Calls}}</td><td>{{.Denied}}</td><td><span class="badge {{tone .Verdict}}">{{.Verdict}}</span></td></tr>{{end}}
</table></div>
{{range .Agents}}{{range .Suggestion}}<div class="card"><div>{{.Summary}}</div>{{if .Command}}<pre class="block">{{.Command}}</pre>{{end}}{{if .Patch}}<pre class="block">{{.Patch}}</pre>{{end}}</div>{{end}}{{end}}
{{range .Policy}}<div class="card"><div>{{.Summary}}</div>{{if .Patch}}<pre class="block">{{.Patch}}</pre>{{end}}</div>{{end}}
{{else}}<p class="muted">No agents with tokens or calls yet.</p>{{end}}{{end}}
<h2>Recent calls</h2>
{{if .Events}}<div class="scroll"><table class="data"><tr><th>Time</th><th>Who</th><th>Tool</th><th>Class</th><th>Outcome</th><th>Approver</th><th>Why</th></tr>
{{range .Events}}<tr><td>{{clock .Time}}</td><td>{{if .Agent}}{{.Agent}}{{if .OnBehalfOf}} for {{.OnBehalfOf}}{{end}}{{else}}anonymous{{end}}</td><td>{{.Tool}}</td><td>{{.Class}}</td><td><span class="badge {{tone .Outcome}}">{{.Outcome}}</span></td><td>{{.Approver}}</td><td class="why">{{if eq .Outcome "denied"}}{{.Error}}{{end}}</td></tr>{{end}}
</table></div>{{else}}<p class="muted">No calls yet.</p>{{end}}
<p class="muted">Updated {{clock .Generated}}; refreshes every 5 seconds.</p>
{{end}}{{template "page-bottom" .P.Page}}{{end}}

{{define "message"}}{{template "page-top" .Page}}
<h1>{{.Title}}</h1><p>{{.Message}}</p>{{if .Link}}<p><a href="{{.Link}}">{{.LinkText}}</a></p>{{end}}
{{template "page-bottom" .Page}}{{end}}
`))

// tone is the badge color for a status, an outcome, or a verdict.
func tone(v any) string {
	switch fmt.Sprint(v) {
	case "approved", "ok", "right-sized":
		return "pass"
	case "pending", "needs-review":
		return "wait"
	case "denied", "expired", "canceled", "over-privileged", "unused":
		return "block"
	}
	return ""
}
