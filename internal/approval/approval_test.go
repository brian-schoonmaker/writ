package approval_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/brian-schoonmaker/writ/internal/approval"
)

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
	if _, err := s.Resolve(r.ID, true, "alice", "ship it"); err != nil {
		t.Fatal(err)
	}
	got := <-done
	if got.Status != approval.Approved || got.Approver != "alice" || got.Comment != "ship it" {
		t.Fatalf("after approve: %+v", got)
	}
	if _, err := s.Resolve(r.ID, false, "bob", ""); !errors.Is(err, approval.ErrAlreadyResolved) {
		t.Errorf("second resolve: %v", err)
	}
}

func TestDenyNeedsApproverName(t *testing.T) {
	s := approval.NewStore()
	r := s.Create(approval.Request{}, time.Minute)
	if _, err := s.Resolve(r.ID, false, "  ", ""); !errors.Is(err, approval.ErrNoApprover) {
		t.Fatalf("want ErrNoApprover, got %v", err)
	}
	if _, err := s.Resolve("apr-nope", true, "a", ""); !errors.Is(err, approval.ErrNotFound) {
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
	if _, err := s.Resolve(r.ID, true, "alice", ""); !errors.Is(err, approval.ErrAlreadyResolved) {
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
	_, _ = s.Resolve(a.ID, true, "x", "")
	if n := len(s.List(approval.Pending)); n != 1 {
		t.Errorf("pending: %d", n)
	}
	if n := len(s.List("")); n != 2 {
		t.Errorf("all: %d", n)
	}
}

func TestHTTP(t *testing.T) {
	s := approval.NewStore()
	mux := http.NewServeMux()
	approval.Register(mux, s)
	ts := httptest.NewServer(mux)
	defer ts.Close()
	r := s.Create(approval.Request{Tool: "trigger_deploy"}, time.Minute)

	post := func(path, body string, headers map[string]string) int {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+path, strings.NewReader(body))
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	good := map[string]string{"Content-Type": "application/json", approval.CSRFHeader: "1"}

	// A cross-site form post can't set the custom header or a JSON type.
	if c := post("/approvals/"+r.ID+"/approve", "approver=evil", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}); c != http.StatusForbidden {
		t.Errorf("form post: %d, want 403", c)
	}
	if c := post("/approvals/"+r.ID+"/approve", `{"approver":"evil"}`, map[string]string{"Content-Type": "application/json"}); c != http.StatusForbidden {
		t.Errorf("no CSRF header: %d, want 403", c)
	}
	if c := post("/approvals/"+r.ID+"/approve", `{"approver":""}`, good); c != http.StatusBadRequest {
		t.Errorf("no approver: %d, want 400", c)
	}
	if c := post("/approvals/apr-nope/approve", `{"approver":"a"}`, good); c != http.StatusNotFound {
		t.Errorf("unknown id: %d, want 404", c)
	}
	if c := post("/approvals/"+r.ID+"/deny", `{"approver":"alice","comment":"not now"}`, good); c != http.StatusOK {
		t.Errorf("deny: %d, want 200", c)
	}
	if c := post("/approvals/"+r.ID+"/approve", `{"approver":"alice"}`, good); c != http.StatusConflict {
		t.Errorf("approve after deny: %d, want 409", c)
	}
	if got, _ := s.Get(r.ID); got.Status != approval.Denied || got.Comment != "not now" {
		t.Errorf("final: %+v", got)
	}

	resp, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") || resp.Header.Get("X-Frame-Options") != "DENY" {
		t.Errorf("UI: %d %s frame=%q", resp.StatusCode, resp.Header.Get("Content-Type"), resp.Header.Get("X-Frame-Options"))
	}
}
