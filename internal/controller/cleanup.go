package controller

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	v1 "github.com/brian-schoonmaker/writ/api/v1alpha1"
)

// maxEnded is how many ended AccessRequests are kept for each gateway. An
// agent can cause thousands a day, and each may hold 16 KB of arguments.
const maxEnded = 200

// RequestCleaner deletes AccessRequests that ended a while ago, or that are
// more than maxEnded for their gateway, oldest first. It never deletes one that
// a call is waiting on. The gateway's audit log is the lasting record.
type RequestCleaner struct {
	// Reader lists AccessRequests. It mustn't be the manager's cache, which
	// would hold all of them in memory.
	Reader client.Reader
	Client client.Writer
	Keep   time.Duration
	Now    func() time.Time // default time.Now
}

// NeedLeaderElection implements manager.LeaderElectionRunnable.
func (c *RequestCleaner) NeedLeaderElection() bool { return true }

// Start implements manager.Runnable.
func (c *RequestCleaner) Start(ctx context.Context) error {
	lg := log.FromContext(ctx).WithName("cleanup")
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		if n, err := c.Clean(ctx); err != nil && ctx.Err() == nil {
			lg.Error(err, "could not delete all old AccessRequests; trying again in a minute", "deleted", n)
		} else if n > 0 {
			lg.Info("deleted old AccessRequests", "count", n)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

// Clean does it once and returns how many it deleted.
func (c *RequestCleaner) Clean(ctx context.Context) (int, error) {
	now := time.Now()
	if c.Now != nil {
		now = c.Now()
	}
	type gateway struct{ namespace, upstream string }
	ended := map[gateway][]client.Object{}
	for next := ""; ; {
		var l v1.AccessRequestList
		if err := c.Reader.List(ctx, &l, client.Limit(50), client.Continue(next)); err != nil {
			return 0, err
		}
		for i := range l.Items {
			if o := &l.Items[i]; hasEnded(o, now) {
				g := gateway{o.Namespace, o.Spec.Upstream}
				// Without its arguments, which add up.
				ended[g] = append(ended[g], &v1.AccessRequest{ObjectMeta: o.ObjectMeta})
			}
		}
		if next = l.Continue; next == "" {
			break
		}
	}

	deleted := 0
	var errs []error
	for _, objs := range ended {
		slices.SortFunc(objs, func(a, b client.Object) int { // newest first
			return cmp.Or(b.GetCreationTimestamp().Compare(a.GetCreationTimestamp().Time), cmp.Compare(a.GetName(), b.GetName()))
		})
		for i, o := range objs {
			if i < maxEnded && now.Sub(o.GetCreationTimestamp().Time) <= c.Keep {
				continue
			}
			uid := o.GetUID()
			err := c.Client.Delete(ctx, o, client.Preconditions{UID: &uid})
			switch {
			case err == nil:
				deleted++
			case client.IgnoreNotFound(err) != nil:
				errs = append(errs, err)
			}
			if ctx.Err() != nil {
				return deleted, ctx.Err()
			}
		}
	}
	return deleted, errors.Join(errs...)
}

// hasEnded reports whether nobody can be waiting on a request: it was decided,
// or it is well past its expiry and its gateway is gone.
func hasEnded(o *v1.AccessRequest, now time.Time) bool {
	switch o.Status.Phase {
	case v1.PhaseApproved, v1.PhaseDenied, v1.PhaseExpired, v1.PhaseCanceled:
		return true
	}
	expires, err := time.Parse(time.RFC3339Nano, o.Spec.Expires)
	return err == nil && now.After(expires.Add(time.Minute))
}
