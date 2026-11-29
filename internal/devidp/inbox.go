package devidp

import (
	"encoding/json"
	"html/template"
	"io"
	"net/http"
	"sync"
	"time"
)

// Inbox is a development webhook receiver standing in for Slack: it keeps
// the last 100 JSON messages posted to /hook and shows them at / and
// /messages.
type Inbox struct {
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
		_ = inboxPage.Execute(w, msgs)
	default:
		http.NotFound(w, r)
	}
}

var inboxPage = template.Must(template.New("inbox").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta http-equiv="refresh" content="3">
<title>Writ dev inbox</title>
<style>body{font:15px/1.5 system-ui,sans-serif;max-width:720px;margin:40px auto;padding:0 16px}
.m{border:1px solid #ccc;border-radius:8px;padding:10px 12px;margin:10px 0;white-space:pre-wrap}
@media (prefers-color-scheme: dark){body{background:#111;color:#eee}.m{border-color:#444}}</style></head>
<body><h1>Writ dev inbox</h1><p>Webhook messages (a stand-in for Slack). Refreshes every 3s.</p>
{{range .}}<div class="m">{{.Received.Format "15:04:05"}} — {{.Text}}</div>{{else}}<p>No messages yet.</p>{{end}}
</body></html>`))
