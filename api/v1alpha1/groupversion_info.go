// Package v1alpha1 contains Writ's Kubernetes API: WritPolicy and
// MCPUpstream (group writ.dev).
//
// The CRD manifests in deploy/k8s/crds and the deepcopy methods in
// zz_deepcopy.go are maintained by hand; crd_test.go fails if the CRD schemas
// and these Go types drift apart.
package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// GroupVersion is the API group and version for Writ's resources.
var GroupVersion = schema.GroupVersion{Group: "writ.dev", Version: "v1alpha1"}

var (
	schemeBuilder = runtime.NewSchemeBuilder(addKnownTypes)
	// AddToScheme adds the types in this group-version to a scheme.
	AddToScheme = schemeBuilder.AddToScheme
)

func addKnownTypes(s *runtime.Scheme) error {
	s.AddKnownTypes(GroupVersion, &WritPolicy{}, &WritPolicyList{}, &MCPUpstream{}, &MCPUpstreamList{},
		&AccessRequest{}, &AccessRequestList{})
	metav1.AddToGroupVersion(s, GroupVersion)
	return nil
}
