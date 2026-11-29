package approval_test

import (
	"context"
	"sync"
	"testing"

	"github.com/brian-schoonmaker/writ/internal/approval"
)

type recorder struct {
	mu     sync.Mutex
	events []string
}

func (r *recorder) Notify(_ context.Context, e approval.Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, e.Kind+" "+e.Request.ID+" "+string(e.Request.Status)+" "+e.Link)
	return nil
}

func TestPoller(t *testing.T) {
	var reqs []approval.Request
	rec := &recorder{}
	p := &approval.Poller{
		List:     func(context.Context) ([]approval.Request, error) { return reqs, nil },
		Notifier: rec,
		Link:     func(id string) string { return "/r/" + id },
	}
	ctx := context.Background()
	reqs = []approval.Request{{ID: "old", Status: approval.Pending}}
	p.Tick(ctx) // baseline: nothing sent for what already exists
	reqs = []approval.Request{{ID: "old", Status: approval.Pending}, {ID: "a", Status: approval.Pending}}
	p.Tick(ctx)
	p.Tick(ctx) // no change, no repeat
	reqs = []approval.Request{{ID: "old", Status: approval.Expired}, {ID: "a", Status: approval.Approved}, {ID: "b", Status: approval.Denied}, {ID: "c", Status: approval.Canceled}}
	p.Tick(ctx)
	want := []string{"requested a pending /r/a", "resolved old expired /r/old", "resolved a approved /r/a", "resolved b denied /r/b"}
	if len(rec.events) != len(want) {
		t.Fatalf("events %q", rec.events)
	}
	for i := range want {
		if rec.events[i] != want[i] {
			t.Errorf("event %d = %q, want %q", i, rec.events[i], want[i])
		}
	}
}
