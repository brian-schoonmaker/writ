package audit

import (
	"context"
	"time"
)

// Lister reads events: a Log, or a gateway's admin API.
type Lister interface {
	List(ctx context.Context, q Query) ([]Event, error)
}

// Each calls fn for every event since then, oldest first, reading in pages.
func Each(ctx context.Context, l Lister, since time.Time, fn func(Event) error) error {
	q := Query{Limit: 1000, Since: since}
	if since.IsZero() {
		q.AfterID = -1 // or List would start with the newest
	}
	for {
		page, err := l.List(ctx, q)
		if err != nil {
			return err
		}
		for _, ev := range page {
			q.AfterID = ev.ID
			if ev.Time.Before(since) { // List compares whole seconds
				continue
			}
			if err := fn(ev); err != nil {
				return err
			}
		}
		if len(page) < q.Limit {
			return nil
		}
	}
}
