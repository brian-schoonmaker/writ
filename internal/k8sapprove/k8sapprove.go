// Package k8sapprove stores approval requests as Kubernetes AccessRequest
// objects, so they outlive any one gateway pod and one approvals site can
// serve every gateway in the cluster.
//
// A gateway (Queue) creates an AccessRequest in its namespace and polls it;
// the approvals site (Store) lists AccessRequests across namespaces and
// writes the decision to their status. The CRD makes the request immutable
// and the decision final; the writ-accessrequests admission policy lets only
// the site approve or deny, and only gateways create, expire, or cancel.
package k8sapprove

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	v1 "github.com/brian-schoonmaker/writ/api/v1alpha1"
	"github.com/brian-schoonmaker/writ/internal/approval"
	"github.com/brian-schoonmaker/writ/internal/k8sapi"
)

const base = "/apis/writ.dev/v1alpha1"

func objPath(ns, name string) string {
	return base + "/namespaces/" + url.PathEscape(ns) + "/accessrequests/" + url.PathEscape(name)
}

// Queue implements approval.Queue for a gateway pod.
type Queue struct {
	API *k8sapi.Client // in-cluster client; Namespace is the pod's
	// Poll is how often a waiting call checks for a decision (default 1s).
	Poll time.Duration
	Now  func() time.Time

	ids     *approval.Store // IDs and local expiry
	closing chan struct{}
	once    sync.Once
}

// NewQueue returns a queue that writes AccessRequests through api.
func NewQueue(api *k8sapi.Client) *Queue {
	return &Queue{API: api, ids: approval.NewStore(), closing: make(chan struct{})}
}

// Close cancels every waiting call and records it as Canceled, so a gateway
// that is shutting down doesn't leave requests on the approvals site that
// nobody is waiting for any more.
func (q *Queue) Close() { q.once.Do(func() { close(q.closing) }) }

func (q *Queue) now() time.Time {
	if q.Now != nil {
		return q.Now()
	}
	return time.Now()
}

// Submit implements approval.Queue: create the AccessRequest, then mark it
// Pending (status can't be set on create).
func (q *Queue) Submit(ctx context.Context, r approval.Request, timeout time.Duration) (approval.Request, error) {
	if q.API.Namespace == "" {
		return approval.Request{}, errors.New("AccessRequests need the pod's namespace")
	}
	local, _ := q.ids.Submit(ctx, r, timeout)
	obj := v1.AccessRequest{
		TypeMeta: metav1.TypeMeta{APIVersion: v1.GroupVersion.String(), Kind: "AccessRequest"},
		ObjectMeta: metav1.ObjectMeta{Name: local.ID, Labels: map[string]string{
			"writ.dev/upstream": r.Upstream, "app.kubernetes.io/managed-by": "writ-gateway",
		}},
		Spec: v1.AccessRequestSpec{
			Upstream: r.Upstream, Tool: r.Tool, Class: r.Class, Args: string(r.Args), Hidden: r.Hidden, Resources: string(r.Resources),
			Reasons: r.Reasons, Agent: r.Agent, OnBehalfOf: r.OnBehalfOf, Client: r.Client,
			Expires: local.Expires.UTC().Format(time.RFC3339Nano),
		},
	}
	if err := q.API.Do(ctx, http.MethodPost, base+"/namespaces/"+url.PathEscape(q.API.Namespace)+"/accessrequests", "", obj, nil); err != nil {
		return approval.Request{}, fmt.Errorf("create AccessRequest: %w", err)
	}
	if err := q.patchStatus(ctx, local.ID, v1.AccessRequestStatus{Phase: v1.PhasePending}); err != nil {
		return approval.Request{}, err
	}
	return local, nil
}

// Wait implements approval.Queue: poll until the site decides, the request
// expires, or ctx ends. Expiring or canceling is a status write that the CRD
// refuses once a decision exists, so whichever comes first wins and both
// sides agree on it.
func (q *Queue) Wait(ctx context.Context, id string) (approval.Request, error) {
	local, err := q.ids.Get(id)
	if err != nil {
		return approval.Request{}, err
	}
	poll := q.Poll
	if poll <= 0 {
		poll = time.Second
	}
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	deadline := time.NewTimer(time.Until(local.Expires))
	defer deadline.Stop()

	for {
		obj, err := q.get(ctx, id)
		if err == nil && decided(obj.Status.Phase) {
			return withDecision(local, obj), nil
		}
		select {
		case <-ctx.Done():
			return q.finish(context.WithoutCancel(ctx), local, v1.PhaseCanceled, approval.Canceled)
		case <-q.closing:
			return q.finish(context.WithoutCancel(ctx), local, v1.PhaseCanceled, approval.Canceled)
		case <-deadline.C:
			return q.finish(ctx, local, v1.PhaseExpired, approval.Expired)
		case <-ticker.C:
		}
	}
}

// finish records Expired or Canceled, unless a decision got there first.
func (q *Queue) finish(ctx context.Context, local approval.Request, phase string, status approval.Status) (approval.Request, error) {
	err := q.patchStatus(ctx, local.ID, v1.AccessRequestStatus{Phase: phase, ResolvedAt: q.now().UTC().Format(time.RFC3339Nano)})
	if err != nil {
		if obj, gerr := q.get(ctx, local.ID); gerr == nil && decided(obj.Status.Phase) {
			return withDecision(local, obj), nil
		}
		// Couldn't record it; the call still ends without approval.
	}
	local.Status = status
	return local, nil
}

func (q *Queue) get(ctx context.Context, id string) (v1.AccessRequest, error) {
	var obj v1.AccessRequest
	err := q.API.Do(ctx, http.MethodGet, objPath(q.API.Namespace, id), "", nil, &obj)
	return obj, err
}

func (q *Queue) patchStatus(ctx context.Context, id string, st v1.AccessRequestStatus) error {
	if err := q.API.Do(ctx, http.MethodPatch, objPath(q.API.Namespace, id)+"/status", "application/merge-patch+json", map[string]any{"status": st}, nil); err != nil {
		return fmt.Errorf("update AccessRequest %s status: %w", id, err)
	}
	return nil
}

func decided(phase string) bool { return phase == v1.PhaseApproved || phase == v1.PhaseDenied }

func withDecision(local approval.Request, obj v1.AccessRequest) approval.Request {
	local.Status = approval.Denied
	if obj.Status.Phase == v1.PhaseApproved {
		local.Status = approval.Approved
	}
	local.Approver, local.Comment, local.Via = obj.Status.Approver, obj.Status.Comment, obj.Status.Via
	local.Resolved, _ = time.Parse(time.RFC3339Nano, obj.Status.ResolvedAt)
	return local
}

// Store is the approvals site's view of every gateway's AccessRequests.
type Store struct {
	API *k8sapi.Client
	Now func() time.Time
}

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// List returns all AccessRequests, oldest first.
func (s *Store) List(ctx context.Context) ([]approval.Request, error) {
	return s.list(ctx, "")
}

func (s *Store) list(ctx context.Context, fieldSelector string) ([]approval.Request, error) {
	q := url.Values{"limit": {strconv.Itoa(k8sapi.PageSize)}}
	if fieldSelector != "" {
		q.Set("fieldSelector", fieldSelector)
	}
	out := []approval.Request{}
	for {
		var l v1.AccessRequestList
		if err := s.API.Do(ctx, http.MethodGet, base+"/accessrequests?"+q.Encode(), "", nil, &l); err != nil {
			return nil, fmt.Errorf("list AccessRequests: %w", err)
		}
		for _, o := range l.Items {
			out = append(out, s.toRequest(o))
		}
		if l.Continue == "" {
			break
		}
		q.Set("continue", l.Continue)
	}
	// creationTimestamp has one-second precision; the nanosecond expiry
	// (creation + timeout) breaks ties.
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if !a.Created.Equal(b.Created) {
			return a.Created.Before(b.Created)
		}
		if !a.Expires.Equal(b.Expires) {
			return a.Expires.Before(b.Expires)
		}
		return a.ID < b.ID
	})
	return out, nil
}

// Get finds a request by ID (its name, unique across namespaces).
func (s *Store) Get(ctx context.Context, id string) (approval.Request, error) {
	r, _, err := s.find(ctx, id)
	return r, err
}

func (s *Store) find(ctx context.Context, id string) (approval.Request, string, error) {
	l, err := s.list(ctx, "metadata.name="+id)
	if err != nil {
		return approval.Request{}, "", err
	}
	if len(l) != 1 {
		return approval.Request{}, "", approval.ErrNotFound
	}
	return l[0], l[0].Namespace, nil
}

// Resolve records an approver's decision. The CRD refuses it if the request
// was already decided, expired, or canceled.
func (s *Store) Resolve(ctx context.Context, id string, approve bool, approver, comment string) (approval.Request, error) {
	if approver == "" {
		return approval.Request{}, approval.ErrNoApprover
	}
	r, ns, err := s.find(ctx, id)
	if err != nil {
		return approval.Request{}, err
	}
	if r.Status != approval.Pending {
		return r, fmt.Errorf("%w (%s)", approval.ErrAlreadyResolved, r.Status)
	}
	phase := v1.PhaseDenied
	if approve {
		phase = v1.PhaseApproved
	}
	st := v1.AccessRequestStatus{Phase: phase, Approver: approver, Via: approval.ViaSSO, Comment: comment, ResolvedAt: s.now().UTC().Format(time.RFC3339Nano)}
	if err := s.API.Do(ctx, http.MethodPatch, objPath(ns, id)+"/status", "application/merge-patch+json", map[string]any{"status": st}, nil); err != nil {
		var se *k8sapi.StatusError
		if errors.As(err, &se) && se.Code == http.StatusUnprocessableEntity {
			cur, _, _ := s.find(ctx, id)
			return cur, fmt.Errorf("%w (%s)", approval.ErrAlreadyResolved, cur.Status)
		}
		return approval.Request{}, fmt.Errorf("record decision: %w", err)
	}
	return s.Get(ctx, id)
}

// toRequest maps an AccessRequest to the shape the site shows. A Pending
// request past its expiry is shown as Expired (its gateway may be gone).
func (s *Store) toRequest(o v1.AccessRequest) approval.Request {
	expires, _ := time.Parse(time.RFC3339Nano, o.Spec.Expires)
	resolved, _ := time.Parse(time.RFC3339Nano, o.Status.ResolvedAt)
	r := approval.Request{
		ID: o.Name, Created: o.CreationTimestamp.Time, Expires: expires,
		Upstream: o.Spec.Upstream, Tool: o.Spec.Tool, Class: o.Spec.Class,
		Args: rawJSON(o.Spec.Args), Hidden: o.Spec.Hidden, Resources: rawJSON(o.Spec.Resources), Reasons: o.Spec.Reasons,
		Client: o.Spec.Client, Agent: o.Spec.Agent, OnBehalfOf: o.Spec.OnBehalfOf,
		Approver: o.Status.Approver, Via: o.Status.Via, Comment: o.Status.Comment, Resolved: resolved,
		Namespace: o.Namespace,
	}
	switch o.Status.Phase {
	case v1.PhaseApproved:
		r.Status = approval.Approved
	case v1.PhaseDenied:
		r.Status = approval.Denied
	case v1.PhaseExpired:
		r.Status = approval.Expired
	case v1.PhaseCanceled:
		r.Status = approval.Canceled
	default:
		r.Status = approval.Pending
		if !expires.IsZero() && s.now().After(expires) {
			r.Status = approval.Expired
		}
	}
	return r
}

func rawJSON(s string) []byte {
	if s == "" {
		return nil
	}
	return []byte(s)
}
