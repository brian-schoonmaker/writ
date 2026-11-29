package audit

import "context"

// Each calls fn for every event, oldest first, reading in pages.
func Each(ctx context.Context, l Log, fn func(Event)) error {
	after := int64(-1)
	for {
		page, err := l.List(ctx, Query{AfterID: after, Limit: 1000})
		if err != nil {
			return err
		}
		for _, ev := range page {
			fn(ev)
			after = ev.ID
		}
		if len(page) < 1000 {
			return nil
		}
	}
}
