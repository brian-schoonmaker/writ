package controller

import (
	"context"
	"fmt"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	v1 "github.com/brian-schoonmaker/writ/api/v1alpha1"
)

// PolicyReconciler turns the WritPolicy named "default" into the bundle in
// Store. Without one, gateways get the built-in default (identity required,
// readwrite, nothing protected). A bundle that fails to build is reported in
// status and the last good bundle keeps being served.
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

	spec := v1.WritPolicySpec{} // built-in default when the policy is deleted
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

// ServeDefault serves the built-in default bundle (identity required,
// no upstream listed, so every call is denied) until a WritPolicy named "default" is
// reconciled. Starting stricter than any policy is the safe direction.
func (r *PolicyReconciler) ServeDefault() error {
	tarball, rev, err := BuildBundle(v1.WritPolicySpec{})
	if err != nil {
		return err
	}
	r.Store.Set(tarball, rev)
	return nil
}

// SetupWithManager registers the reconciler. Only spec changes (generation)
// trigger it, so its own status updates don't loop.
func (r *PolicyReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&v1.WritPolicy{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Named("writpolicy").
		Complete(r)
}
