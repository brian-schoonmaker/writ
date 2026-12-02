// Package labui serves the scenario lab's web console: the React app in
// web/lab, built into dist/ (npm run build, or make lab-ui) and embedded in
// the writ binary. Without a build it serves a page saying how to make one;
// the API works either way.
package labui

import (
	"bytes"
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
)

//go:embed all:dist
var dist embed.FS

// Built reports whether the console was built into this binary.
func Built() bool {
	_, err := fs.Stat(dist, "dist/index.html")
	return err == nil
}

// csp allows only the console's own scripts, styles, and API.
const csp = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; font-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

// Handler serves the console. Paths without a file (client-side routes like
// /scenarios/sso-approval) get index.html.
func Handler() http.Handler {
	sub, _ := fs.Sub(dist, "dist")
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
		if !Built() {
			h.Set("Content-Type", "text/html; charset=utf-8")
			h.Set("Cache-Control", "no-store")
			_, _ = w.Write([]byte(notBuilt))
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

const notBuilt = `<!doctype html>
<meta charset="utf-8"><title>Writ lab</title>
<style>body{font:16px/1.5 system-ui,sans-serif;max-width:40rem;margin:3rem auto;padding:0 1rem}code{background:#f0f0ee;padding:0 .2em}</style>
<h1>Writ scenario lab</h1>
<p>The API is running, but this binary was built without the web console.</p>
<p>Build it (needs Node 22): <code>make lab</code> builds the console and starts the lab, or <code>make lab-ui</code> builds it only.</p>
<ul>
<li><a href="/api/v1/openapi.yaml">API description (OpenAPI)</a></li>
<li><a href="/api/v1/scenarios">Scenarios</a> · <a href="/api/v1/setups">Setups</a> · <a href="/api/v1/runs">Runs</a></li>
</ul>
`
