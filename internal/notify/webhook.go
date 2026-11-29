// Package notify delivers approval events to people.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/brian-schoonmaker/writ/internal/approval"
)

// Webhook posts Slack-compatible messages ({"text": "..."}, mrkdwn) to an
// incoming-webhook URL. Slack, Mattermost, and Rocket.Chat accept them; the
// URL is a secret.
type Webhook struct {
	URL  string
	HTTP *http.Client
}

// Notify implements approval.Notifier.
func (w *Webhook) Notify(ctx context.Context, e approval.Event) error {
	body, err := json.Marshal(map[string]string{"text": Text(e)})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	c := w.HTTP
	if c == nil {
		c = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := c.Do(req) //nolint:gosec // operator-configured webhook
	if err != nil {
		// The URL carries the secret; don't let it reach the logs.
		return fmt.Errorf("webhook post failed: %w", stripURL(err))
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("webhook answered %s", resp.Status)
	}
	return nil
}

// stripURL drops the request URL that net/http puts in its errors.
func stripURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

// esc escapes text for Slack mrkdwn.
var esc = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace

// Text renders an event as a Slack mrkdwn message.
func Text(e approval.Event) string {
	r := e.Request
	who := "an anonymous caller"
	if r.Agent != "" {
		who = esc(r.Agent)
		if r.OnBehalfOf != "" {
			who += " (for " + esc(r.OnBehalfOf) + ")"
		}
	}
	call := fmt.Sprintf("`%s` on %s", esc(r.Tool), esc(r.Upstream))
	var b strings.Builder
	switch {
	case e.Kind == "requested":
		fmt.Fprintf(&b, ":lock: *Approval needed:* %s wants to run %s", who, call)
		for _, reason := range r.Reasons {
			b.WriteString("\n• " + esc(reason))
		}
		if e.Link != "" {
			fmt.Fprintf(&b, "\n<%s|Review request %s>", e.Link, esc(r.ID))
		} else {
			fmt.Fprintf(&b, "\nRequest %s", esc(r.ID))
		}
		fmt.Fprintf(&b, " (expires %s)", r.Expires.UTC().Format("15:04:05 UTC"))
	case r.Status == approval.Approved:
		fmt.Fprintf(&b, ":white_check_mark: *Approved* by %s: %s by %s (request %s)", esc(r.Approver), call, who, esc(r.ID))
	case r.Status == approval.Denied:
		fmt.Fprintf(&b, ":no_entry: *Denied* by %s: %s by %s (request %s)", esc(r.Approver), call, who, esc(r.ID))
	default:
		fmt.Fprintf(&b, ":hourglass: *Expired* with no decision: %s by %s (request %s)", call, who, esc(r.ID))
	}
	if r.Comment != "" && e.Kind == "resolved" {
		b.WriteString("\n> " + esc(r.Comment))
	}
	return b.String()
}
