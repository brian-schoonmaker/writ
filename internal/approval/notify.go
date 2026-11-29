package approval

import (
	"context"
	"log/slog"
	"time"
)

// Event is something approvers may want to hear about.
type Event struct {
	// Kind is "requested" (a call is waiting) or "resolved" (approved,
	// denied, or expired).
	Kind    string
	Request Request
	// Link is the request's page on the approvals site, if there is one.
	Link string
}

// Notifier tells approvers about events (e.g. a Slack webhook).
type Notifier interface {
	Notify(ctx context.Context, e Event) error
}

// Notifying wraps a Queue and sends events to a Notifier. Notifications are
// best-effort: they run in the background and a failure is only logged, so a
// broken webhook never blocks or denies a call.
type Notifying struct {
	Queue
	Notifier Notifier
	// Link returns the approvals page URL for a request ID (nil: no links).
	Link func(id string) string
	Log  *slog.Logger
}

// Submit implements Queue.
func (n *Notifying) Submit(ctx context.Context, r Request, timeout time.Duration) (Request, error) {
	req, err := n.Queue.Submit(ctx, r, timeout)
	if err == nil {
		n.send(ctx, "requested", req)
	}
	return req, err
}

// Wait implements Queue.
func (n *Notifying) Wait(ctx context.Context, id string) (Request, error) {
	req, err := n.Queue.Wait(ctx, id)
	if err == nil && req.Status != Canceled && req.Status != Pending {
		n.send(ctx, "resolved", req)
	}
	return req, err
}

func (n *Notifying) send(ctx context.Context, kind string, r Request) {
	e := Event{Kind: kind, Request: r}
	if n.Link != nil {
		e.Link = n.Link(r.ID)
	}
	// Detached from the call: the agent may hang up before Slack answers.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	go func() {
		defer cancel()
		if err := n.Notifier.Notify(ctx, e); err != nil && n.Log != nil {
			n.Log.Warn("approval notification failed", "approval", r.ID, "kind", kind, "error", err)
		}
	}()
}
