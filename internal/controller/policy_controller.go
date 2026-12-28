package controller

import (
	"context"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlopts "sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	v1 "github.com/brian-schoonmaker/writ/api/v1alpha1"
)

// PolicyReconciler turns the WritPolicy named "default" into the bundle in
// Store. Without one, gateways get the built-in default, which lists no
// upstream, so every call is denied. A bundle that fails to build is reported
// in status and the last good bundle keeps being served.
type PolicyReconciler struct {
	client.Client
	Store *BundleStore
	// Build is BuildBundle; tests replace it.
	Build func(v1.WritPolicySpec) ([]byte, string, error)
}

// Reconcile implements reconcile.Reconciler.
func (r *PolicyReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	lg := log.FromContext(ctx)
	build := r.Build
	if build == nil {
		build = BuildBundle
	}

	var p v1.WritPolicy
	err := r.Get(ctx, req.NamespacedName, &p)
	if client.IgnoreNotFound(err) != nil {
		return ctrl.Result{}, err
	}
	notFound := err != nil

	if req.Name != v1.DefaultPolicyName {
		if notFound {
			return ctrl.Result{}, nil //nolint:nilerr // deleted: nothing to do
		}
		return ctrl.Result{}, r.setStatus(ctx, &p, metav1.ConditionFalse, v1.ReasonNotDefault,
			fmt.Sprintf("not in effect: only the WritPolicy named %q is served", v1.DefaultPolicyName), "")
	}

	spec := v1.WritPolicySpec{} // built-in default when there is no policy: every call is denied
	if !notFound {
		spec = p.Spec
	}
	tarball, rev, err := build(spec)
	if err != nil {
		lg.Error(err, "policy bundle failed to build; keeping the last good one", "revision", r.Store.Revision())
		if notFound {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, r.setStatus(ctx, &p, metav1.ConditionFalse, v1.ReasonCompileFailed,
			err.Error()+"; gateways keep the last good bundle", r.Store.Revision())
	}
	r.Store.Set(tarball, rev)
	lg.Info("serving policy bundle", "revision", rev, "default", notFound)
	if notFound {
		return ctrl.Result{}, nil //nolint:nilerr // deleted: the default is served
	}
	return ctrl.Result{}, r.setStatus(ctx, &p, metav1.ConditionTrue, v1.ReasonCompiled,
		"compiled and served to gateways", rev)
}

func (r *PolicyReconciler) setStatus(ctx context.Context, p *v1.WritPolicy, status metav1.ConditionStatus, reason, msg, rev string) error {
	p.Status.ObservedGeneration = p.Generation
	p.Status.BundleRevision = rev
	meta.SetStatusCondition(&p.Status.Conditions, metav1.Condition{
		Type: v1.ConditionReady, Status: status, Reason: reason, Message: msg, ObservedGeneration: p.Generation,
	})
	return r.Status().Update(ctx, p)
}

// serveFirst decides what to serve when the controller starts. Without a
// WritPolicy nothing would trigger Reconcile, and gateways that are starting
// would wait for a bundle forever. Until this is done the store has none, so
// gateways that are already running keep the policy they have.
type serveFirst struct{ r *PolicyReconciler }

// NeedLeaderElection implements manager.LeaderElectionRunnable.
func (serveFirst) NeedLeaderElection() bool { return false }

// Start implements manager.Runnable.
func (f serveFirst) Start(ctx context.Context) error {
	for {
		_, err := f.r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKey{Name: v1.DefaultPolicyName}})
		if err == nil || ctx.Err() != nil || f.r.Store.Revision() != "" {
			return nil //nolint:nilerr // stopping, or a policy is served
		}
		log.FromContext(ctx).Error(err, "could not read the WritPolicy; trying again")
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(time.Second):
		}
	}
}

// SetupWithManager registers the reconciler. Only spec changes (generation)
// trigger it, so its own status updates don't loop. It runs on every replica,
// not just the leader, since gateways fetch the bundle from any of them.
func (r *PolicyReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if err := mgr.Add(serveFirst{r}); err != nil {
		return err
	}
	everyReplica := false
	return ctrl.NewControllerManagedBy(mgr).
		For(&v1.WritPolicy{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Named("writpolicy").
		WithOptions(ctrlopts.Options{NeedLeaderElection: &everyReplica}).
		Complete(r)
}
