// Package webui is what Writ's web pages share: one stylesheet (base.css,
// which the scenario lab's console imports as well) and, for the pages Go
// renders itself, the frame around them with the same bar on top.
package webui

import (
	_ "embed"
	"errors"
	"fmt"
	"html/template"
	"net/url"
	"strings"
)

//go:embed base.css
var css string

// Link is a page or a site in the bar.
type Link struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	// Current marks the page being shown.
	Current bool `json:"-"`
}

// Sites are the other Writ sites a deployment has, to link to from each. It
// is a repeatable flag: -site-link 'Approvals=https://approvals.example.com'.
type Sites []Link

// SitesUsage describes the flag.
const SitesUsage = "link to another site in the page's top bar, as name=URL, e.g. Approvals=https://approvals.example.com (repeatable)"

// String implements flag.Value.
func (s *Sites) String() string {
	var out []string
	for _, l := range *s {
		out = append(out, l.Name+"="+l.URL)
	}
	return strings.Join(out, " ")
}

// Set implements flag.Value.
func (s *Sites) Set(v string) error {
	name, raw, ok := strings.Cut(v, "=")
	if !ok || strings.TrimSpace(name) == "" {
		return errors.New("want name=URL")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("%q: want an http(s) URL", raw)
	}
	*s = append(*s, Link{Name: strings.TrimSpace(name), URL: raw})
	return nil
}

// Page is the frame around a page's content.
type Page struct {
	Title string
	// Site is what the bar calls this site: "approvals", "inbox".
	Site string
	// Refresh reloads the page every so many seconds (0: never).
	Refresh int
	Pages   []Link
	Sites   []Link
	// User is who's signed in; CSRF goes with the sign-out form.
	User, CSRF string
	// Narrow suits pages of text and forms.
	Narrow bool
}

// New returns a template set with "page-top" and "page-bottom", which take a
// Page and go around the content. The pages need no scripts, and their CSP
// must allow inline styles.
func New(name string) *template.Template {
	return template.Must(template.New(name).Funcs(template.FuncMap{
		"basecss": func() template.CSS { return template.CSS(css) }, //nolint:gosec // our own file
	}).Parse(frame))
}

const frame = `{{define "page-top"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
{{if .Refresh}}<meta http-equiv="refresh" content="{{.Refresh}}">{{end}}
<title>{{.Title}} · Writ {{.Site}}</title>
<style>{{basecss}}</style></head><body>
<header class="topbar">
<a class="brand" href="/"><span class="brand-mark" aria-hidden="true">W</span> Writ {{.Site}}</a>
<nav class="pages" aria-label="Main">{{range .Pages}}<a href="{{.URL}}"{{if .Current}} class="active" aria-current="page"{{end}}>{{.Name}}</a>{{end}}</nav>
{{if .Sites}}<nav class="sites" aria-label="Other sites">{{range .Sites}}<a href="{{.URL}}">{{.Name}}</a>{{end}}</nav>{{end}}
{{if .User}}<form class="account" method="post" action="/logout"><span>{{.User}}</span><input type="hidden" name="csrf" value="{{.CSRF}}"><button class="small">Sign out</button></form>{{end}}
</header>
<main{{if .Narrow}} class="narrow"{{end}}>{{end}}
{{define "page-bottom"}}</main></body></html>{{end}}`
