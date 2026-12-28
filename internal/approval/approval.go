// Package approval holds tool calls that policy says need a human's approval.
//
// The gateway creates a Request and waits on it. An approver resolves it on
// the approvals site (signed in with SSO; package approvalweb) or, on a
// gateway without one, through the admin API (writ approve / writ deny).
// Requests that nobody resolves expire and count as denied. Pending requests
// live in memory: if the gateway stops, the waiting calls end too.
package approval

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Status is where a request stands.
type Status string

// Statuses.
const (
	Pending  Status = "pending"
	Approved Status = "approved"
	Denied   Status = "denied"
	Expired  Status = "expired"
	Canceled Status = "canceled" // the agent gave up waiting
)

// Request is one call awaiting approval. Args are complete except for the
// values listed in Hidden.
type Request struct {
	ID       string          `json:"id"`
	Status   Status          `json:"status"`
	Created  time.Time       `json:"created"`
	Expires  time.Time       `json:"expires"`
	Upstream string          `json:"upstream"`
	Tool     string          `json:"tool"`
	Class    string          `json:"class"`
	Args     json.RawMessage `json:"args"`
	// Hidden lists the arguments whose values Args leaves out because they
	// look like secrets, e.g. "envVars[0].value". Approvers are told.
	Hidden    []string        `json:"hidden,omitempty"`
	Resources json.RawMessage `json:"resources,omitempty"`
	Reasons   []string        `json:"reasons"`
	Client    string          `json:"client"`
	Session   string          `json:"session"`
	// Namespace is set for requests stored as Kubernetes AccessRequests.
	Namespace string `json:"namespace,omitempty"`
	// Agent and OnBehalfOf come from the caller's verified token, if any.
	Agent      string `json:"agent,omitempty"`
	OnBehalfOf string `json:"onBehalfOf,omitempty"`
	// Set when resolved.
	Approver string `json:"approver,omitempty"`
	// Via says how the approver was identified: ViaSSO (a verified sign-in
	// on the approvals page) or ViaAdmin (a name given to the admin API).
	Via      string    `json:"via,omitempty"`
	Comment  string    `json:"comment,omitempty"`
	Resolved time.Time `json:"resolved,omitzero"`

	done chan struct{}
}

// Errors from ResolveVia.
var (
	ErrNotFound        = errors.New("approval request not found")
	ErrAlreadyResolved = errors.New("approval request already resolved")
	ErrNoApprover      = errors.New("an approver name is required")
)

// Queue is where calls wait for a human. Store (in memory, resolved through
// the admin API) implements it; other backends can be added.
type Queue interface {
	// Submit registers a pending request that expires after timeout.
	Submit(ctx context.Context, r Request, timeout time.Duration) (Request, error)
	// Wait blocks until the request is resolved, expires, or ctx ends.
	Wait(ctx context.Context, id string) (Request, error)
}

// Submit implements Queue.
func (s *Store) Submit(_ context.Context, r Request, timeout time.Duration) (Request, error) {
	return s.Create(r, timeout), nil
}

// Store holds requests. Resolved requests are kept (up to keep) so approvers
// can see recent history.
type Store struct {
	mu   sync.Mutex
	reqs map[string]*Request
	keep int
	now  func() time.Time
}

// NewStore returns an empty store.
func NewStore() *Store {
	return &Store{reqs: map[string]*Request{}, keep: 200, now: time.Now}
}

// Create registers a pending request that expires after timeout.
func (s *Store) Create(r Request, timeout time.Duration) Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	r.ID = newID()
	r.Status = Pending
	r.Created = now
	r.Expires = now.Add(timeout)
	r.done = make(chan struct{})
	s.reqs[r.ID] = &r
	s.prune()
	return r.copy() // under the lock: it can be resolved from now on
}

// Wait blocks until the request is resolved, expires, or ctx ends, and
// returns its final state. Expiry and cancellation resolve it as Expired or
// Canceled, so a late approval can't apply to a call that already ended.
func (s *Store) Wait(ctx context.Context, id string) (Request, error) {
	s.mu.Lock()
	r, ok := s.reqs[id]
	s.mu.Unlock()
	if !ok {
		return Request{}, ErrNotFound
	}
	timer := time.NewTimer(time.Until(r.Expires))
	defer timer.Stop()

	// finish fails only if an approver resolved it at the same moment; the
	// stored state is the truth either way.
	select {
	case <-r.done:
	case <-timer.C:
		_, _ = s.finish(id, Expired, "", "", "")
	case <-ctx.Done():
		_, _ = s.finish(id, Canceled, "", "", "")
	}
	return s.Get(id)
}

// How an approver was identified.
const (
	ViaSSO   = "sso"
	ViaAdmin = "admin"
	// ViaLab is a decision made by a lab scenario as a named person, with
	// the approver policy applied as on the approvals site.
	ViaLab = "lab"
)

// ResolveVia approves or denies a pending request, recording how the
// approver was identified.
func (s *Store) ResolveVia(id string, approve bool, approver, comment, via string) (Request, error) {
	approver = strings.TrimSpace(approver)
	if approver == "" {
		return Request{}, ErrNoApprover
	}
	status := Denied
	if approve {
		status = Approved
	}
	return s.finish(id, status, approver, comment, via)
}

func (s *Store) finish(id string, status Status, approver, comment, via string) (Request, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.reqs[id]
	if !ok {
		return Request{}, ErrNotFound
	}
	if r.Status != Pending {
		return r.copy(), fmt.Errorf("%w (%s)", ErrAlreadyResolved, r.Status)
	}
	r.Status, r.Approver, r.Comment, r.Via, r.Resolved = status, approver, comment, via, s.now()
	close(r.done)
	return r.copy(), nil
}

// Get returns a request.
func (s *Store) Get(id string) (Request, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.reqs[id]
	if !ok {
		return Request{}, ErrNotFound
	}
	return r.copy(), nil
}

// List returns requests with the given status (all if empty), oldest first.
func (s *Store) List(status Status) []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Request{}
	for _, r := range s.reqs {
		if status == "" || r.Status == status {
			out = append(out, r.copy())
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	return out
}

func (r *Request) copy() Request {
	c := *r
	c.done = nil
	return c
}

// prune drops the oldest resolved requests beyond keep. Callers hold mu.
func (s *Store) prune() {
	var resolved []*Request
	for _, r := range s.reqs {
		if r.Status != Pending {
			resolved = append(resolved, r)
		}
	}
	if len(resolved) <= s.keep {
		return
	}
	sort.Slice(resolved, func(i, j int) bool { return resolved[i].Resolved.Before(resolved[j].Resolved) })
	for _, r := range resolved[:len(resolved)-s.keep] {
		delete(s.reqs, r.ID)
	}
}

func newID() string {
	b := make([]byte, 5)
	_, _ = rand.Read(b)
	return "apr-" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
}
