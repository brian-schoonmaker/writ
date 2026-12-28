// Package labui serves the scenario lab's web console: the React app in
// web/lab, built into dist/ (npm run build, or make lab-ui) and embedded in
// the writ binary. Without a build it serves a page saying how to make one;
// the API works either way.
package labui

import (
	"bytes"
	"embed"
	"html/template"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/brian-schoonmaker/writ/internal/webui"
)

//go:embed all:dist
var dist embed.FS

// console is the build, or an empty directory.
func console() fs.FS {
	sub, _ := fs.Sub(dist, "dist")
	return sub
}

// Built reports whether the console was built into this binary.
func Built() bool { return built(console()) }

func built(console fs.FS) bool {
	_, err := fs.Stat(console, "index.html")
	return err == nil
}

// csp allows only the console's own scripts, styles, and API.
const csp = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; font-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

// Handler serves the console. Paths without a file (client-side routes like
// /scenarios/sso-approval) get index.html.
func Handler() http.Handler { return handler(console()) }

func handler(sub fs.FS) http.Handler {
	files := http.FileServerFS(sub)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !built(sub) {
			h.Set("Content-Type", "text/html; charset=utf-8")
			h.Set("Cache-Control", "no-store")
			// This page's styles are inline; the console's are files.
			h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; frame-ancestors 'none'")
			_ = notBuilt.Execute(w, webui.Page{Title: "Scenario lab", Site: "lab", Narrow: true})
			return
		}
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if p != "" && !strings.HasPrefix(p, ".") {
			if info, err := fs.Stat(sub, p); err == nil && !info.IsDir() {
				if strings.HasPrefix(p, "assets/") { // content-hashed names
					h.Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				files.ServeHTTP(w, r)
				return
			}
		}
		index, err := fs.ReadFile(sub, "index.html")
		if err != nil {
			http.Error(w, "console unavailable", http.StatusInternalServerError)
			return
		}
		h.Set("Cache-Control", "no-cache")
		http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(index))
	})
}

var notBuilt = template.Must(webui.New("not built").Parse(`{{template "page-top" .}}
<h1>The console isn't in this build</h1>
<p>The API is running, but this binary was built without the web console.</p>
<p>Build it (needs Node 22): <code>make lab</code> builds the console and starts the lab, or <code>make lab-ui</code> builds it only.</p>
<ul>
<li><a href="/api/v1/openapi.yaml">API description (OpenAPI)</a></li>
<li><a href="/api/v1/scenarios">Scenarios</a> · <a href="/api/v1/setups">Setups</a> · <a href="/api/v1/runs">Runs</a></li>
</ul>
{{template "page-bottom" .}}`))
