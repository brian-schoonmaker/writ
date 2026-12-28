package k8sapprove_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	v1 "github.com/brian-schoonmaker/writ/api/v1alpha1"
	"github.com/brian-schoonmaker/writ/internal/approval"
	"github.com/brian-schoonmaker/writ/internal/k8sapi"
	"github.com/brian-schoonmaker/writ/internal/k8sapprove"
)

// fakeAPI stores AccessRequests like the API server, including the CRD's
// rule that a decision is final (422 on any change after Pending).
type fakeAPI struct {
	mu   sync.Mutex
	objs map[string]*v1.AccessRequest // by name
}

const nsPrefix = "/apis/writ.dev/v1alpha1/namespaces/"

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, _ := io.ReadAll(r.Body)
	if r.URL.Path == "/apis/writ.dev/v1alpha1/accessrequests" && r.Method == http.MethodGet {
		l := v1.AccessRequestList{Items: []v1.AccessRequest{}}
		want, _ := strings.CutPrefix(r.URL.Query().Get("fieldSelector"), "metadata.name=")
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		for _, name := range slices.Sorted(maps.Keys(f.objs)) {
			if (want != "" && name != want) || name <= r.URL.Query().Get("continue") {
				continue
			}
			if limit > 0 && len(l.Items) == limit {
				l.Continue = l.Items[limit-1].Name
				break
			}
			l.Items = append(l.Items, *f.objs[name])
		}
		_ = json.NewEncoder(w).Encode(l)
		return
	}
	rest, ok := strings.CutPrefix(r.URL.Path, nsPrefix)
	if !ok {
		http.NotFound(w, r)
		return
	}
	parts := strings.Split(rest, "/") // ns, accessrequests, [name], [status]
	ns := parts[0]
	switch {
	case r.Method == http.MethodPost && len(parts) == 2:
		var o v1.AccessRequest
		_ = json.Unmarshal(b, &o)
		o.Namespace, o.CreationTimestamp = ns, metav1.Now()
		o.Status = v1.AccessRequestStatus{} // status is ignored on create
		f.objs[o.Name] = &o
		_ = json.NewEncoder(w).Encode(o)
	case r.Method == http.MethodGet && len(parts) == 3:
		o, ok := f.objs[parts[2]]
		if !ok || o.Namespace != ns {
			http.Error(w, `{"message":"not found"}`, http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(o)
	case r.Method == http.MethodPatch && len(parts) == 4 && parts[3] == "status":
		o, ok := f.objs[parts[2]]
		if !ok || o.Namespace != ns {
			http.Error(w, `{"message":"not found"}`, http.StatusNotFound)
			return
		}
		var p struct{ Status v1.AccessRequestStatus }
		_ = json.Unmarshal(b, &p)
		if o.Status.Phase != "" && o.Status.Phase != v1.PhasePending && p.Status != o.Status {
			http.Error(w, `{"message":"an AccessRequest's decision is final"}`, http.StatusUnprocessableEntity)
			return
		}
		o.Status = p.Status
		_ = json.NewEncoder(w).Encode(o)
	default:
		http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusBadRequest)
	}
}

func (f *fakeAPI) get(name string) v1.AccessRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return *f.objs[name]
}

func setup(t *testing.T) (*k8sapprove.Queue, *k8sapprove.Store, *fakeAPI) {
	t.Helper()
	f := &fakeAPI{objs: map[string]*v1.AccessRequest{}}
	ts := httptest.NewServer(f)
	t.Cleanup(ts.Close)
	q := k8sapprove.NewQueue(&k8sapi.Client{Base: ts.URL, Namespace: "demo"})
	q.Poll = 10 * time.Millisecond
	return q, &k8sapprove.Store{API: &k8sapi.Client{Base: ts.URL}}, f
}

func submit(t *testing.T, q *k8sapprove.Queue, timeout time.Duration) approval.Request {
	t.Helper()
	r, err := q.Submit(context.Background(), approval.Request{
		Upstream: "render", Tool: "trigger_deploy", Class: "destructive", Agent: "deploy-agent@demo",
		Args: []byte(`{"serviceId":"srv-1"}`), Reasons: []string{"production"},
	}, timeout)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestSiteApprovesGatewayProceeds(t *testing.T) {
	q, site, f := setup(t)
	r := submit(t, q, time.Minute)
	if o := f.get(r.ID); o.Status.Phase != v1.PhasePending || o.Namespace != "demo" || o.Spec.Tool != "trigger_deploy" {
		t.Fatalf("created: %+v", o)
	}
	// The site sees it, from any namespace, with the gateway's details.
	got, err := site.Get(context.Background(), r.ID)
	if err != nil || got.Status != approval.Pending || got.Namespace != "demo" || string(got.Args) != `{"serviceId":"srv-1"}` {
		t.Fatalf("site view: %+v %v", got, err)
	}
	go func() {
		time.Sleep(30 * time.Millisecond)
		if _, err := site.Resolve(context.Background(), r.ID, true, "bob@example.com", "ok"); err != nil {
			t.Error(err)
		}
	}()
	final, err := q.Wait(context.Background(), r.ID)
	if err != nil || final.Status != approval.Approved || final.Approver != "bob@example.com" || final.Via != approval.ViaSSO {
		t.Fatalf("gateway saw: %+v %v", final, err)
	}
	// A second decision is refused.
	if _, err := site.Resolve(context.Background(), r.ID, false, "carol@example.com", ""); !errors.Is(err, approval.ErrAlreadyResolved) {
		t.Fatalf("second decision: %v", err)
	}
}

func TestDeniedWithComment(t *testing.T) {
	q, site, _ := setup(t)
	r := submit(t, q, time.Minute)
	go func() {
		time.Sleep(30 * time.Millisecond)
		_, _ = site.Resolve(context.Background(), r.ID, false, "bob@example.com", "freeze")
	}()
	final, _ := q.Wait(context.Background(), r.ID)
	if final.Status != approval.Denied || final.Comment != "freeze" {
		t.Fatalf("%+v", final)
	}
}

func TestExpiryIsRecordedAndFinal(t *testing.T) {
	q, site, f := setup(t)
	r := submit(t, q, 50*time.Millisecond)
	final, _ := q.Wait(context.Background(), r.ID)
	if final.Status != approval.Expired || f.get(r.ID).Status.Phase != v1.PhaseExpired {
		t.Fatalf("%+v / %+v", final, f.get(r.ID).Status)
	}
	if _, err := site.Resolve(context.Background(), r.ID, true, "bob@example.com", ""); !errors.Is(err, approval.ErrAlreadyResolved) {
		t.Fatalf("late approval: %v", err)
	}
}

// If the site approves just as the gateway's timer fires, the gateway's
// Expired write is refused and it honors the approval: both sides agree.
func TestDecisionBeatsExpiry(t *testing.T) {
	q, site, f := setup(t)
	q.Poll = time.Hour // after its first look, the gateway only acts when it expires
	r := submit(t, q, 150*time.Millisecond)
	done := make(chan approval.Request)
	go func() { final, _ := q.Wait(context.Background(), r.ID); done <- final }()
	time.Sleep(50 * time.Millisecond) // the gateway has looked: still Pending
	if _, err := site.Resolve(context.Background(), r.ID, true, "bob@example.com", ""); err != nil {
		t.Fatal(err)
	}
	final := <-done
	if final.Status != approval.Approved || f.get(r.ID).Status.Phase != v1.PhaseApproved {
		t.Fatalf("gateway %+v, stored %+v", final, f.get(r.ID).Status)
	}
}

func TestCanceledWhenAgentHangsUp(t *testing.T) {
	q, _, f := setup(t)
	r := submit(t, q, time.Minute)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(30 * time.Millisecond); cancel() }()
	final, _ := q.Wait(ctx, r.ID)
	if final.Status != approval.Canceled || f.get(r.ID).Status.Phase != v1.PhaseCanceled {
		t.Fatalf("%+v / %+v", final, f.get(r.ID).Status)
	}
}

// A Pending request whose gateway disappeared shows as expired and can't be
// approved.
func TestOrphanedPendingShowsExpired(t *testing.T) {
	q, site, _ := setup(t)
	r := submit(t, q, time.Minute)
	site.Now = func() time.Time { return time.Now().Add(2 * time.Minute) }
	got, _ := site.Get(context.Background(), r.ID)
	if got.Status != approval.Expired {
		t.Fatalf("%+v", got)
	}
	if _, err := site.Resolve(context.Background(), r.ID, true, "bob@example.com", ""); !errors.Is(err, approval.ErrAlreadyResolved) {
		t.Fatalf("approving an orphan: %v", err)
	}
}

func TestListAndNotFound(t *testing.T) {
	q, site, _ := setup(t)
	a := submit(t, q, time.Minute)
	b := submit(t, q, time.Minute)
	l, err := site.List(context.Background())
	if err != nil || len(l) != 2 || l[0].ID != a.ID || l[1].ID != b.ID {
		t.Fatalf("list: %+v %v", l, err)
	}
	if _, err := site.Get(context.Background(), "apr-nope"); !errors.Is(err, approval.ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
}

func TestCloseCancelsWaitingCalls(t *testing.T) {
	q, _, f := setup(t)
	r := submit(t, q, time.Minute)
	go func() { time.Sleep(30 * time.Millisecond); q.Close() }()
	final, _ := q.Wait(context.Background(), r.ID)
	if final.Status != approval.Canceled || f.get(r.ID).Status.Phase != v1.PhaseCanceled {
		t.Fatalf("%+v / %+v", final, f.get(r.ID).Status)
	}
}

// However many there are, and however long their arguments.
func TestSiteListsEveryRequest(t *testing.T) {
	q, site, _ := setup(t)
	args, _ := json.Marshal(map[string]string{"text": strings.Repeat("x", 16000)})
	made := map[string]bool{}
	for range 130 { // about 2 MB
		r, err := q.Submit(t.Context(), approval.Request{Upstream: "render", Tool: "t", Args: args}, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		made[r.ID] = true
	}
	l, err := site.List(t.Context())
	if err != nil || len(l) != len(made) {
		t.Fatalf("listed %d of %d: %v", len(l), len(made), err)
	}
	for _, r := range l {
		if !made[r.ID] || len(r.Args) != len(args) {
			t.Errorf("%s: %d bytes of arguments", r.ID, len(r.Args))
		}
		delete(made, r.ID)
	}
}
