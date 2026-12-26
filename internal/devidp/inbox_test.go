package devidp

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The inbox shows links the way Slack would, and only web links.
func TestInboxShowsLinks(t *testing.T) {
	in := &Inbox{}
	for _, text := range []string{
		`*Approval needed* for a &lt;b&gt;\n<http://localhost:8793/r/apr_1?a=1&amp;b=2|Review request apr_1> (expires soon)`,
		`bare <https://example.com/x>`,
		`<javascript:alert(1)|click> <script>alert(2)</script>`,
	} {
		w := httptest.NewRecorder()
		in.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/hook", strings.NewReader(`{"text":"`+text+`"}`)))
		if w.Code != http.StatusOK {
			t.Fatal(w.Code, w.Body)
		}
	}
	get := func(path string) string {
		w := httptest.NewRecorder()
		in.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w.Body.String()
	}
	page := get("/")
	for _, want := range []string{
		`<a href="http://localhost:8793/r/apr_1?a=1&amp;b=2" target="_blank" rel="noopener noreferrer">Review request apr_1</a> (expires soon)`,
		`for a &lt;b&gt;`,
		`>https://example.com/x</a>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("missing %q in\n%s", want, page)
		}
	}
	if strings.Contains(page, "<script") || strings.Count(page[strings.Index(page, "<main"):], "<a ") != 2 {
		t.Errorf("only http(s) links become links:\n%s", page)
	}
	if strings.Index(page, "bare") > strings.Index(page, "Review request") {
		t.Error("newest first")
	}
	if raw := get("/messages"); !strings.Contains(raw, `|Review request apr_1`) {
		t.Errorf("/messages keeps the text as sent: %s", raw)
	}
}
