package controller_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1 "github.com/brian-schoonmaker/writ/api/v1alpha1"
	"github.com/brian-schoonmaker/writ/internal/controller"
)

func TestOldRequestsAreDeleted(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	request := func(name, upstream, phase string, age time.Duration) *v1.AccessRequest {
		created := now.Add(-age)
		return &v1.AccessRequest{
			ObjectMeta: metav1.ObjectMeta{Namespace: "demo", Name: name, UID: types.UID(name), CreationTimestamp: metav1.NewTime(created)},
			Spec:       v1.AccessRequestSpec{Upstream: upstream, Tool: "t", Expires: created.Add(10 * time.Minute).Format(time.RFC3339Nano)},
			Status:     v1.AccessRequestStatus{Phase: phase},
		}
	}
	const day = 24 * time.Hour
	objs := []client.Object{
		request("waiting", "render", v1.PhasePending, 5*time.Minute),
		request("just-created", "render", "", time.Second),
		request("recent", "render", v1.PhaseApproved, 6*day),
		request("abandoned-recently", "render", v1.PhasePending, day),
		request("old-approved", "render", v1.PhaseApproved, 8*day),
		request("old-canceled", "render", v1.PhaseCanceled, 8*day),
		request("old-abandoned", "render", v1.PhasePending, 8*day),
		request("old-never-pending", "render", "", 8*day),
		request("quiet", "files", v1.PhaseDenied, 6*day), // another gateway's flood doesn't push it out
	}
	for i := range 205 {
		objs = append(objs, request(fmt.Sprintf("busy-%03d", i), "busy", v1.PhaseExpired, time.Hour+time.Duration(i)*time.Minute))
	}
	c := newClient(t, objs...)
	cleaner := &controller.RequestCleaner{Reader: c, Client: c, Keep: 7 * day, Now: func() time.Time { return now }}
	if n, err := cleaner.Clean(t.Context()); n != 4+5 || err != nil {
		t.Errorf("deleted %d: %v", n, err)
	}

	var left v1.AccessRequestList
	if err := c.List(t.Context(), &left); err != nil {
		t.Fatal(err)
	}
	var names []string
	busy := 0
	for _, o := range left.Items {
		if o.Spec.Upstream == "busy" {
			busy++
			if o.Name > "busy-199" {
				t.Errorf("kept %s over a newer one", o.Name)
			}
			continue
		}
		names = append(names, o.Name)
	}
	slices.Sort(names)
	if want := []string{"abandoned-recently", "just-created", "quiet", "recent", "waiting"}; !slices.Equal(names, want) || busy != 200 {
		t.Errorf("left %v and %d busy ones, want %v and 200", names, busy, want)
	}
	if n, err := cleaner.Clean(t.Context()); n != 0 || err != nil {
		t.Errorf("again: %d %v", n, err)
	}
}
