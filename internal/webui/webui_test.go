package webui

import (
	"html/template"
	"strings"
	"testing"
)

func TestSites(t *testing.T) {
	var s Sites
	for _, v := range []string{"Lab=http://localhost:8804", "Inbox = https://x.example/a?b=c"} {
		if err := s.Set(strings.Replace(v, " = ", "=", 1)); err != nil {
			t.Errorf("%s: %v", v, err)
		}
	}
	if got := s.String(); got != "Lab=http://localhost:8804 Inbox=https://x.example/a?b=c" {
		t.Errorf("sites: %s", got)
	}
	for _, v := range []string{"", "Lab", "=http://x", "Lab=x.example", "Lab=javascript:alert(1)", "Lab=javascript://x/%0aalert(1)", "Lab=http://"} {
		if err := s.Set(v); err == nil {
			t.Errorf("%q: accepted", v)
		}
	}
}

func TestFrame(t *testing.T) {
	page := template.Must(New("t").Parse(`{{template "page-top" .}}<p>hi</p>{{template "page-bottom" .}}`))
	render := func(p Page) string {
		t.Helper()
		var b strings.Builder
		if err := page.Execute(&b, p); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	got := render(Page{Title: "<b>", Site: "lab", Refresh: 3, User: "a@example.com", CSRF: "tok", Narrow: true,
		Pages: []Link{{Name: "One", URL: "/", Current: true}, {Name: "Two", URL: "/two"}}, Sites: Sites{{Name: "Inbox", URL: "http://localhost:1"}}})
	for _, want := range []string{
		"<title>&lt;b&gt; · Writ lab</title>", `http-equiv="refresh" content="3"`, `<a href="/" class="active" aria-current="page">One</a><a href="/two">Two</a>`,
		`<a href="http://localhost:1">Inbox</a>`, "a@example.com", `name="csrf" value="tok"`, `<main class="narrow"><p>hi</p></main>`,
		"--accent: #3a5ccc", "@media (max-width: 760px)", `name="viewport"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q", want)
		}
	}
	got = render(Page{Title: "t", Site: "lab"})
	for _, not := range []string{"http-equiv", "Sign out", "Other sites", "narrow\">", "<script"} {
		if strings.Contains(got, not) {
			t.Errorf("an empty page has %q", not)
		}
	}
}
