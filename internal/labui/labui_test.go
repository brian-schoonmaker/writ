package labui

import (
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func get(t *testing.T, h http.Handler, path string) (*http.Response, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	resp := rec.Result()
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

// Both, whether or not the console is built on this machine.
func TestServesConsoleOrExplains(t *testing.T) {
	page := func(text string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(text)} }
	for _, tt := range []struct {
		name      string
		console   fs.FS
		csp, body string
	}{
		{"built", fstest.MapFS{"index.html": page(`<div id="root">`)}, "script-src 'self'", `<div id="root">`},
		// No scripts there, so it allows none.
		{"not built", fstest.MapFS{".gitkeep": page("")}, "default-src 'none'; style-src 'unsafe-inline'", "built without the web console"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := handler(tt.console)
			resp, body := get(t, h, "/scenarios/sso-approval") //nolint:bodyclose // closed in get
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status %d", resp.StatusCode)
			}
			csp := resp.Header.Get("Content-Security-Policy")
			if !strings.Contains(csp, tt.csp) || !strings.Contains(csp, "frame-ancestors 'none'") {
				t.Errorf("CSP %q", csp)
			}
			if !strings.Contains(body, tt.body) {
				t.Errorf("client routes should get the page: %.200s", body)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", nil))
			if rec.Code != http.StatusMethodNotAllowed {
				t.Errorf("POST: %d", rec.Code)
			}
		})
	}
}
