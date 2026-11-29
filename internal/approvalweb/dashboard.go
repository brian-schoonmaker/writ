package approvalweb

import (
	"context"
	"net/http"
	"time"

	"github.com/brian-schoonmaker/writ/internal/approval"
	"github.com/brian-schoonmaker/writ/internal/audit"
	"github.com/brian-schoonmaker/writ/internal/policy"
	"github.com/brian-schoonmaker/writ/internal/privilege"
	"github.com/brian-schoonmaker/writ/internal/upstream"
)

// Dashboard is one gateway's single-tenant overview: recent calls, pending
// approvals, the least-privilege report, and its upstream credential. Only
// a site served by the gateway itself has these (its audit log, tokens, and
// credential).
type Dashboard struct {
	Upstream string
	// Events returns the most recent n audit events, oldest first.
	Events func(ctx context.Context, n int) ([]audit.Event, error)
	// Counts tallies every call since a time.
	Counts func(ctx context.Context, since time.Time) (Counts, error)
	// Report returns the least-privilege report for the last 14 days.
	Report func(ctx context.Context) (privilege.Report, error)
	// Credential describes the upstream credential, or nil.
	Credential func() *upstream.CredentialStatus
}

// Counts are call totals for the dashboard's tiles.
type Counts struct {
	Calls, Denied, Approved int
}

// CountEvents tallies events since a time: denied calls, and calls a human
// approved that then ran.
func CountEvents(events func(func(audit.Event)) error, since time.Time) (Counts, error) {
	var c Counts
	err := events(func(ev audit.Event) {
		if ev.Time.Before(since) {
			return
		}
		c.Calls++
		if ev.Outcome == audit.Denied {
			c.Denied++
		} else if ev.Approver != "" {
			c.Approved++
		}
	})
	return c, err
}

// ViewerPolicy decides who may view the dashboard (OPA implements it).
type ViewerPolicy interface {
	DecideViewer(ctx context.Context, in policy.ApproverInput) (policy.Decision, error)
}

type dashboardData struct {
	Upstream                         string
	Calls24h, Denied24h, Approved24h int
	Pending                          int
	Events                           []audit.Event
	Report                           *privilege.Report
	ReportError                      string
	Credential                       *upstream.CredentialStatus
	Generated                        time.Time
}

func (s *Server) dashboard(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.requireSession(w, r)
	if !ok {
		return
	}
	if s.Dashboard == nil {
		http.NotFound(w, r)
		return
	}
	vp, ok := s.Policy.(ViewerPolicy)
	var why []string
	if ok {
		d, err := vp.DecideViewer(r.Context(), policy.ApproverInput{
			Approver: policy.Approver{Email: sess.Email, Name: sess.Name, Issuer: s.Issuer},
			Request:  policy.ApprovalRequest{Upstream: s.Dashboard.Upstream},
		})
		switch {
		case err != nil:
			s.Log.Error("dashboard policy failed; refusing", "error", err)
			ok, why = false, []string{"the dashboard policy could not be evaluated"}
		case !d.Allow:
			ok, why = false, d.Reasons
		}
	} else {
		why = []string{"this site's policy has no dashboard rule"}
	}
	if !ok {
		s.page(w, http.StatusForbidden, "message", pageData{Title: "Not allowed", Session: sess, Message: joinReasons(why), Link: "/", LinkText: "Approvals"})
		return
	}

	data := dashboardData{Upstream: s.Dashboard.Upstream, Generated: s.now()}
	if c, err := s.Dashboard.Counts(r.Context(), s.now().Add(-24*time.Hour)); err != nil {
		s.Log.Error("dashboard: count calls", "error", err)
	} else {
		data.Calls24h, data.Denied24h, data.Approved24h = c.Calls, c.Denied, c.Approved
	}
	events, err := s.Dashboard.Events(r.Context(), 20)
	if err != nil {
		s.Log.Error("dashboard: audit events", "error", err)
	}
	for i := len(events) - 1; i >= 0; i-- {
		data.Events = append(data.Events, events[i]) // newest first
	}
	if reqs, err := s.Store.List(r.Context()); err == nil {
		for _, q := range reqs {
			if q.Status == approval.Pending {
				data.Pending++
			}
		}
	}
	if rep, err := s.Dashboard.Report(r.Context()); err != nil {
		data.ReportError = err.Error()
	} else {
		data.Report = &rep
	}
	if s.Dashboard.Credential != nil {
		data.Credential = s.Dashboard.Credential()
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := pages.ExecuteTemplate(w, "dashboard", struct {
		P pageData
		D dashboardData
	}{pageData{Title: "Dashboard", Session: sess, Refresh: true}, data}); err != nil {
		s.Log.Error("render dashboard", "error", err)
	}
}

func joinReasons(r []string) string {
	out := ""
	for i, s := range r {
		if i > 0 {
			out += "; "
		}
		out += s
	}
	return out
}
