package approvalweb

import (
	"html/template"
	"time"
)

var pages = template.Must(template.New("").Funcs(template.FuncMap{
	"clock": func(t time.Time) string { return t.UTC().Format("15:04:05 UTC") },
	"left": func(t time.Time) string {
		d := time.Until(t).Round(time.Second)
		if d <= 0 {
			return "expiring"
		}
		return d.String() + " left"
	},
}).Parse(`
{{define "top"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
{{if .Refresh}}<meta http-equiv="refresh" content="5">{{end}}
<title>{{.Title}} · Writ</title>
<style>
:root{--bg:#fff;--fg:#1a1a1a;--muted:#666;--line:#ddd;--card:#fafafa;--ok:#1a7f37;--bad:#c62828;--warn:#9a6700;--accent:#3451b2}
@media (prefers-color-scheme: dark){:root{--bg:#121212;--fg:#eaeaea;--muted:#9a9a9a;--line:#333;--card:#1b1b1b;--ok:#4cc26b;--bad:#ef6b6b;--warn:#d9a21b;--accent:#8aa4ff}}
body{background:var(--bg);color:var(--fg);font:15px/1.5 system-ui,-apple-system,sans-serif;max-width:760px;margin:0 auto;padding:16px}
header{display:flex;justify-content:space-between;align-items:center;gap:12px;border-bottom:1px solid var(--line);padding-bottom:10px;margin-bottom:16px;flex-wrap:wrap}
header a{color:var(--fg);text-decoration:none;font-weight:600}
header form{margin:0} header span{color:var(--muted);font-size:13px}
a{color:var(--accent)}
.card{background:var(--card);border:1px solid var(--line);border-radius:10px;padding:12px 14px;margin:10px 0;display:block;color:inherit;text-decoration:none}
.muted{color:var(--muted);font-size:13px}
.pill{display:inline-block;border-radius:99px;padding:1px 9px;font-size:12px;font-weight:600;border:1px solid currentColor}
.pending{color:var(--warn)}.approved{color:var(--ok)}.denied,.expired,.canceled{color:var(--bad)}
pre{background:var(--card);border:1px solid var(--line);border-radius:8px;padding:10px;overflow-x:auto;font-size:13px}
dl{display:grid;grid-template-columns:max-content 1fr;gap:4px 14px} dt{color:var(--muted)} dd{margin:0;overflow-wrap:anywhere}
textarea{width:100%;box-sizing:border-box;min-height:60px;background:var(--bg);color:var(--fg);border:1px solid var(--line);border-radius:8px;padding:8px;font:inherit}
button{font:inherit;padding:8px 16px;border-radius:8px;border:1px solid var(--line);background:var(--card);color:var(--fg);cursor:pointer}
button.approve{background:var(--ok);border-color:var(--ok);color:#fff} button.deny{border-color:var(--bad);color:var(--bad)}
.notice{border-left:3px solid var(--bad);padding:6px 10px;background:var(--card)}
.actions{display:flex;gap:8px;margin-top:8px}
</style></head><body>
<header><a href="/">Writ approvals</a>
{{if .Session.Email}}<form method="post" action="/logout"><span>{{.Session.Email}}</span> <input type="hidden" name="csrf" value="{{.Session.CSRF}}"><button>Sign out</button></form>{{end}}
</header>{{end}}

{{define "bottom"}}</body></html>{{end}}

{{define "summary"}}<strong>{{.Tool}}</strong> on {{.Upstream}} <span class="pill {{.Status}}">{{.Status}}</span>
<div class="muted">{{if .Agent}}{{.Agent}}{{if .OnBehalfOf}} for {{.OnBehalfOf}}{{end}}{{else}}anonymous caller{{end}} · {{.ID}} · {{clock .Created}}{{if .Approver}} · {{.Status}} by {{.Approver}}{{end}}</div>{{end}}

{{define "list"}}{{template "top" .}}
<h1>Waiting for approval</h1>
{{range .Pending}}<a class="card" href="/r/{{.ID}}">{{template "summary" .}}<div class="muted">{{left .Expires}}</div></a>
{{else}}<p class="muted">Nothing is waiting. This page refreshes every 5 seconds.</p>{{end}}
{{if .Recent}}<h2>Recent</h2>{{range .Recent}}<a class="card" href="/r/{{.ID}}">{{template "summary" .}}</a>{{end}}{{end}}
{{template "bottom" .}}{{end}}

{{define "request"}}{{template "top" .}}{{with .Request}}
<h1>{{.Tool}} on {{.Upstream}} <span class="pill {{.Status}}">{{.Status}}</span></h1>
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
{{if .Resources}}<h2>Targets</h2><pre>{{.Resources}}</pre>{{end}}
{{if .Args}}<h2>Arguments</h2><pre>{{.Args}}</pre>{{end}}
{{if eq .Request.Status "pending"}}
{{if .Allowed}}<form method="post" action="/r/{{.Request.ID}}">
<input type="hidden" name="csrf" value="{{.Session.CSRF}}">
<label class="muted" for="comment">Comment (optional, shown to the agent if you deny)</label>
<textarea id="comment" name="comment" maxlength="500"></textarea>
<div class="actions"><button class="approve" name="action" value="approve">Approve</button><button class="deny" name="action" value="deny">Deny</button></div>
</form>
{{else}}<p class="notice">You can't decide this request: {{range $i, $r := .Denials}}{{if $i}}; {{end}}{{$r}}{{end}}</p>{{end}}
{{end}}
{{template "bottom" .}}{{end}}

{{define "message"}}{{template "top" .}}
<h1>{{.Title}}</h1><p>{{.Message}}</p>{{if .Link}}<p><a href="{{.Link}}">{{.LinkText}}</a></p>{{end}}
{{template "bottom" .}}{{end}}
`))
