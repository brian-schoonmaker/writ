package notify_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brian-schoonmaker/writ/internal/approval"
	"github.com/brian-schoonmaker/writ/internal/notify"
)

func TestWebhookFlow(t *testing.T) {
	var mu sync.Mutex
	var got []string
	hook := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var m struct{ Text string }
		b, _ := io.ReadAll(r.Body)
		if r.Header.Get("Content-Type") != "application/json" || json.Unmarshal(b, &m) != nil {
			t.Errorf("bad webhook body %q", b)
		}
		mu.Lock()
		got = append(got, m.Text)
		mu.Unlock()
	}))
	defer hook.Close()

	store := approval.NewStore()
	q := &approval.Notifying{Queue: store, Notifier: &notify.Webhook{URL: hook.URL}, Link: func(id string) string { return "https://approvals.example/r/" + id }}
	req, err := q.Submit(context.Background(), approval.Request{
		Upstream: "render", Tool: "trigger_deploy", Agent: "deploy-bot", OnBehalfOf: "alice",
		Reasons: []string{`service srv-1 (api <prod>) is in protected environment "production"`},
	}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(50 * time.Millisecond)
		_, _ = store.ResolveVia(req.ID, true, "bob@example.com", "ok & go", approval.ViaSSO)
	}()
	if _, err := q.Wait(context.Background(), req.ID); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n == 2 || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("messages: %q", got)
	}
	for _, want := range []string{"*Approval needed:* deploy-bot (for alice) wants to run `trigger_deploy` on render", "<https://approvals.example/r/" + req.ID + "|Review request " + req.ID + ">", "(api &lt;prod&gt;)"} {
		if !strings.Contains(got[0], want) {
			t.Errorf("request message missing %q:\n%s", want, got[0])
		}
	}
	if !strings.Contains(got[1], "*Approved* by bob@example.com") || !strings.Contains(got[1], "> ok &amp; go") {
		t.Errorf("resolution message: %s", got[1])
	}
}

// A failing webhook never blocks or denies the call, and doesn't leak its
// secret URL in errors.
func TestWebhookFailureIsHarmless(t *testing.T) {
	err := (&notify.Webhook{URL: "http://127.0.0.1:1/services/T000/B000/SECRET"}).Notify(context.Background(), approval.Event{Kind: "requested"})
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("err = %v", err)
	}
	store := approval.NewStore()
	q := &approval.Notifying{Queue: store, Notifier: &notify.Webhook{URL: "http://127.0.0.1:1/x"}}
	req, err := q.Submit(context.Background(), approval.Request{Tool: "t"}, time.Minute)
	if err != nil || req.Status != approval.Pending {
		t.Fatalf("submit: %+v %v", req, err)
	}
}

func TestExpiredText(t *testing.T) {
	txt := notify.Text(approval.Event{Kind: "resolved", Request: approval.Request{ID: "a1", Tool: "t", Upstream: "u", Status: approval.Expired}})
	if !strings.Contains(txt, "*Expired* with no decision") || !strings.Contains(txt, "anonymous caller") {
		t.Fatal(txt)
	}
}
