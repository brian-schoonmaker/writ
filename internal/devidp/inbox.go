package devidp

import (
	"encoding/json"
	"html/template"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/brian-schoonmaker/writ/internal/webui"
)

// Inbox is a development webhook receiver standing in for Slack: it keeps
// the last 100 JSON messages posted to /hook and shows them at / and
// /messages.
type Inbox struct {
	// Sites are linked to from the page.
	Sites []webui.Link

	mu   sync.Mutex
	msgs []Message
}

// Message is one received webhook body.
type Message struct {
	Received time.Time       `json:"received"`
	Body     json.RawMessage `json:"body"`
	Text     string          `json:"text"`
}

// ServeHTTP implements http.Handler.
func (in *Inbox) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/hook":
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
		if err != nil || !json.Valid(b) {
			http.Error(w, "body must be JSON", http.StatusBadRequest)
			return
		}
		var v struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(b, &v)
		in.mu.Lock()
		in.msgs = append(in.msgs, Message{Received: time.Now(), Body: b, Text: v.Text})
		if len(in.msgs) > 100 {
			in.msgs = in.msgs[len(in.msgs)-100:]
		}
		in.mu.Unlock()
		_, _ = w.Write([]byte("ok"))
	case r.Method == http.MethodGet && r.URL.Path == "/messages":
		in.mu.Lock()
		msgs := append([]Message{}, in.msgs...)
		in.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"messages": msgs})
	case r.Method == http.MethodGet && r.URL.Path == "/":
		in.mu.Lock()
		msgs := append([]Message{}, in.msgs...)
		in.mu.Unlock()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
		type shown struct {
			Received time.Time
			Parts    []part
		}
		var view []shown
		for i := len(msgs) - 1; i >= 0; i-- { // newest first
			view = append(view, shown{msgs[i].Received, parts(msgs[i].Text)})
		}
		_ = inboxPage.Execute(w, map[string]any{
			"Page":     webui.Page{Title: "Inbox", Site: "dev inbox", Refresh: 3, Sites: in.Sites, Narrow: true},
			"Messages": view,
		})
	default:
		http.NotFound(w, r)
	}
}

// part is a piece of a message: text, or a link when URL is set.
type part struct{ Text, URL string }

// linkRE matches Slack's links, <url> and <url|label>, for web URLs only.
var linkRE = regexp.MustCompile(`<(https?://[^|<>\s]+)(?:\|([^<>]*))?>`)

// parts splits Slack mrkdwn into text and links, the way Slack shows them.
// Text is unescaped here and escaped again by the page's template.
func parts(text string) []part {
	unesc := strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&").Replace
	var out []part
	at := 0
	for _, m := range linkRE.FindAllStringSubmatchIndex(text, -1) {
		if m[0] > at {
			out = append(out, part{Text: unesc(text[at:m[0]])})
		}
		p := part{URL: unesc(text[m[2]:m[3]])}
		p.Text = p.URL
		if m[4] >= 0 && m[4] < m[5] {
			p.Text = unesc(text[m[4]:m[5]])
		}
		out = append(out, p)
		at = m[1]
	}
	if at < len(text) {
		out = append(out, part{Text: unesc(text[at:])})
	}
	return out
}

var inboxPage = template.Must(webui.New("inbox").Parse(`{{template "page-top" .Page}}
<h1>Inbox</h1><p class="muted">Webhook messages: a development stand-in for Slack. Newest first; refreshes every 3 seconds.</p>
<div class="list">{{range .Messages}}<div class="card message"><span class="muted">{{.Received.Format "15:04:05"}}</span> {{range .Parts}}{{if .URL}}<a href="{{.URL}}" target="_blank" rel="noopener noreferrer">{{.Text}}</a>{{else}}{{.Text}}{{end}}{{end}}</div>{{else}}<p class="empty">No messages yet. They arrive when a call needs approval.</p>{{end}}</div>
{{template "page-bottom" .Page}}`))
