package approval

import (
	"context"
	"log/slog"
	"time"
)

// Poller notifies about requests it finds in a shared store (e.g. Kubernetes
// AccessRequests) instead of wrapping the gateway that creates them: one
// approvals site holds the webhook secret for every gateway.
//
// Requests that exist when it starts are taken as already announced.
type Poller struct {
	List     func(ctx context.Context) ([]Request, error)
	Notifier Notifier
	Link     func(id string) string
	Interval time.Duration // default 2s
	Log      *slog.Logger

	seen map[string]Status
}

// Run polls until ctx ends.
func (p *Poller) Run(ctx context.Context) {
	interval := p.Interval
	if interval <= 0 {
		interval = 2 * time.Second
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		p.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Tick checks once and sends what's new. The first successful tick only
// records what's there.
func (p *Poller) Tick(ctx context.Context) {
	reqs, err := p.List(ctx)
	if err != nil {
		if p.Log != nil {
			p.Log.Warn("approval notifications: list failed", "error", err)
		}
		return
	}
	first, before := p.seen == nil, p.seen
	p.seen = make(map[string]Status, len(reqs)) // forgets deleted ones
	for _, r := range reqs {
		prev, known := before[r.ID]
		p.seen[r.ID] = r.Status
		if first || (known && prev == r.Status) {
			continue
		}
		switch {
		case r.Status == Pending:
			p.send(ctx, "requested", r)
		case r.Status == Canceled:
		case !known || prev == Pending:
			// Missed the pending state (decided between polls): still say
			// how it ended.
			p.send(ctx, "resolved", r)
		}
	}
}

func (p *Poller) send(ctx context.Context, kind string, r Request) {
	e := Event{Kind: kind, Request: r}
	if p.Link != nil {
		e.Link = p.Link(r.ID)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := p.Notifier.Notify(ctx, e); err != nil && p.Log != nil {
		p.Log.Warn("approval notification failed", "approval", r.ID, "kind", kind, "error", err)
	}
}
