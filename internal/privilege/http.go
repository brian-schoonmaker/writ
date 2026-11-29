package privilege

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/brian-schoonmaker/writ/internal/audit"
	"github.com/brian-schoonmaker/writ/internal/identity"
)

// Tokens lists every token the gateway issued (identity.Issuer.List with
// all set).
type Tokens func(ctx context.Context) ([]identity.Record, error)

// Handler serves GET /report/privileges?since=14d on the admin API.
func Handler(upstream string, l audit.Log, tokens Tokens, now func() time.Time) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		window := 14 * 24 * time.Hour
		if s := r.URL.Query().Get("since"); s != "" {
			d, err := ParseWindow(s)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			window = d
		}
		rep, err := Build(r.Context(), upstream, l, tokens, window, now)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	}
}

// Build reads the audit log and tokens and analyzes the last window.
func Build(ctx context.Context, upstream string, l audit.Log, tokens Tokens, window time.Duration, now func() time.Time) (Report, error) {
	until := now().UTC()
	since := until.Add(-window)
	var events []audit.Event
	err := audit.Each(ctx, l, func(ev audit.Event) {
		if !ev.Time.Before(since) {
			events = append(events, ev)
		}
	})
	if err != nil {
		return Report{}, fmt.Errorf("read audit log: %w", err)
	}
	toks, err := tokens(ctx)
	if err != nil {
		return Report{}, fmt.Errorf("list tokens: %w", err)
	}
	return Analyze(upstream, events, toks, since, until), nil
}

// ParseWindow accepts Go durations plus a "d" (days) suffix, e.g. 14d, 36h.
// Windows longer than a year are refused.
func ParseWindow(s string) (time.Duration, error) {
	var d time.Duration
	if n, ok := strings.CutSuffix(s, "d"); ok {
		days, err := strconv.Atoi(n)
		if err != nil {
			return 0, fmt.Errorf("since %q: want e.g. 14d or 36h", s)
		}
		d = time.Duration(days) * 24 * time.Hour
	} else {
		var err error
		if d, err = time.ParseDuration(s); err != nil {
			return 0, fmt.Errorf("since %q: want e.g. 14d or 36h", s)
		}
	}
	if d <= 0 || d > 366*24*time.Hour {
		return 0, fmt.Errorf("since %q: must be between 1s and 366d", s)
	}
	return d, nil
}
