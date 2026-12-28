package approval_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/brian-schoonmaker/writ/internal/approval"
)

// resolve decides as the admin API does.
func resolve(s *approval.Store, id string, approve bool, who, comment string) (approval.Request, error) {
	return s.ResolveVia(id, approve, who, comment, approval.ViaAdmin)
}

func waitAsync(ctx context.Context, s *approval.Store, id string) chan approval.Request {
	ch := make(chan approval.Request, 1)
	go func() {
		r, _ := s.Wait(ctx, id)
		ch <- r
	}()
	return ch
}

func TestApprove(t *testing.T) {
	s := approval.NewStore()
	r := s.Create(approval.Request{Tool: "trigger_deploy"}, time.Minute)
	if !strings.HasPrefix(r.ID, "apr-") || r.Status != approval.Pending {
		t.Fatalf("created %+v", r)
	}
	done := waitAsync(context.Background(), s, r.ID)
	if _, err := resolve(s, r.ID, true, "alice", "ship it"); err != nil {
		t.Fatal(err)
	}
	got := <-done
	if got.Status != approval.Approved || got.Approver != "alice" || got.Comment != "ship it" {
		t.Fatalf("after approve: %+v", got)
	}
	if _, err := resolve(s, r.ID, false, "bob", ""); !errors.Is(err, approval.ErrAlreadyResolved) {
		t.Errorf("second resolve: %v", err)
	}
}

func TestDenyNeedsApproverName(t *testing.T) {
	s := approval.NewStore()
	r := s.Create(approval.Request{}, time.Minute)
	if _, err := resolve(s, r.ID, false, "  ", ""); !errors.Is(err, approval.ErrNoApprover) {
		t.Fatalf("want ErrNoApprover, got %v", err)
	}
	if _, err := resolve(s, "apr-nope", true, "a", ""); !errors.Is(err, approval.ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestExpiresAndCantBeApprovedLate(t *testing.T) {
	s := approval.NewStore()
	r := s.Create(approval.Request{}, 50*time.Millisecond)
	got, _ := s.Wait(context.Background(), r.ID)
	if got.Status != approval.Expired {
		t.Fatalf("status %s, want expired", got.Status)
	}
	if _, err := resolve(s, r.ID, true, "alice", ""); !errors.Is(err, approval.ErrAlreadyResolved) {
		t.Errorf("late approval must fail: %v", err)
	}
}

func TestCanceledWhenAgentGivesUp(t *testing.T) {
	s := approval.NewStore()
	r := s.Create(approval.Request{}, time.Minute)
	ctx, cancel := context.WithCancel(context.Background())
	done := waitAsync(ctx, s, r.ID)
	cancel()
	if got := <-done; got.Status != approval.Canceled {
		t.Fatalf("status %s, want canceled", got.Status)
	}
}

func TestListFilters(t *testing.T) {
	s := approval.NewStore()
	a := s.Create(approval.Request{Tool: "a"}, time.Minute)
	s.Create(approval.Request{Tool: "b"}, time.Minute)
	_, _ = resolve(s, a.ID, true, "x", "")
	if n := len(s.List(approval.Pending)); n != 1 {
		t.Errorf("pending: %d", n)
	}
	if n := len(s.List("")); n != 2 {
		t.Errorf("all: %d", n)
	}
}

// An approver can answer the moment a request is listed, while the call that
// made it is still being handed its copy. Run with -race.
func TestAnsweredWhileSubmitting(t *testing.T) {
	s := approval.NewStore()
	stop := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			for _, r := range s.List(approval.Pending) {
				_, _ = resolve(s, r.ID, true, "alice", "")
			}
			select {
			case <-stop:
				return
			default:
			}
		}
	}()
	for range 500 {
		if r, err := s.Submit(context.Background(), approval.Request{Tool: "t"}, time.Minute); err != nil || r.Status != approval.Pending {
			t.Errorf("submitted %+v: %v", r, err)
		}
	}
	close(stop)
	<-stopped
}
