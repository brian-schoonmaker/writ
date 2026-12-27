package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// Deepcopy methods, written by hand in the shape controller-gen produces.
// TestDeepCopyIsDeep checks that copies share no memory with the original.

// DeepCopyInto copies the receiver into out.
func (in *UpstreamPolicy) DeepCopyInto(out *UpstreamPolicy) {
	*out = *in
	if in.Environments != nil {
		out.Environments = make(map[string]string, len(in.Environments))
		for k, v := range in.Environments {
			out.Environments[k] = v
		}
	}
	if in.ProtectedEnvironments != nil {
		out.ProtectedEnvironments = append([]string(nil), in.ProtectedEnvironments...)
	}
	if in.ApprovalClasses != nil {
		out.ApprovalClasses = append([]string(nil), in.ApprovalClasses...)
	}
	if in.ApprovalTimeoutSeconds != nil {
		v := *in.ApprovalTimeoutSeconds
		out.ApprovalTimeoutSeconds = &v
	}
}

// DeepCopyInto copies the receiver into out.
func (in *WritPolicySpec) DeepCopyInto(out *WritPolicySpec) {
	*out = *in
	if in.Upstreams != nil {
		out.Upstreams = make(map[string]UpstreamPolicy, len(in.Upstreams))
		for k, v := range in.Upstreams {
			var c UpstreamPolicy
			v.DeepCopyInto(&c)
			out.Upstreams[k] = c
		}
	}
	if in.Approvers != nil {
		out.Approvers = make(map[string][]string, len(in.Approvers))
		for k, v := range in.Approvers {
			out.Approvers[k] = append([]string(nil), v...)
		}
	}
}

func copyConditions(in []metav1.Condition) []metav1.Condition {
	if in == nil {
		return nil
	}
	out := make([]metav1.Condition, len(in))
	for i := range in {
		in[i].DeepCopyInto(&out[i])
	}
	return out
}

// DeepCopyInto copies the receiver into out.
func (in *WritPolicyStatus) DeepCopyInto(out *WritPolicyStatus) {
	*out = *in
	out.Conditions = copyConditions(in.Conditions)
}

// DeepCopyInto copies the receiver into out.
func (in *WritPolicy) DeepCopyInto(out *WritPolicy) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

// DeepCopy returns a deep copy.
func (in *WritPolicy) DeepCopy() *WritPolicy {
	if in == nil {
		return nil
	}
	out := new(WritPolicy)
	in.DeepCopyInto(out)
	return out
}

// DeepCopyObject implements runtime.Object.
func (in *WritPolicy) DeepCopyObject() runtime.Object { return in.DeepCopy() }

// DeepCopyInto copies the receiver into out.
func (in *WritPolicyList) DeepCopyInto(out *WritPolicyList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		out.Items = make([]WritPolicy, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

// DeepCopy returns a deep copy.
func (in *WritPolicyList) DeepCopy() *WritPolicyList {
	if in == nil {
		return nil
	}
	out := new(WritPolicyList)
	in.DeepCopyInto(out)
	return out
}

// DeepCopyObject implements runtime.Object.
func (in *WritPolicyList) DeepCopyObject() runtime.Object { return in.DeepCopy() }

// DeepCopyInto copies the receiver into out.
func (in *MCPUpstreamSpec) DeepCopyInto(out *MCPUpstreamSpec) {
	*out = *in
	if in.CredentialsSecretRef != nil {
		v := *in.CredentialsSecretRef
		out.CredentialsSecretRef = &v
	}
	if in.ToolClasses != nil {
		out.ToolClasses = make(map[string]string, len(in.ToolClasses))
		for k, v := range in.ToolClasses {
			out.ToolClasses[k] = v
		}
	}
	if in.Replicas != nil {
		v := *in.Replicas
		out.Replicas = &v
	}
	if in.AgentLimits != nil {
		v := *in.AgentLimits
		if v.CallsPerMinute != nil {
			n := *v.CallsPerMinute
			v.CallsPerMinute = &n
		}
		if v.WaitingApprovals != nil {
			n := *v.WaitingApprovals
			v.WaitingApprovals = &n
		}
		out.AgentLimits = &v
	}
	if in.Storage != nil {
		v := *in.Storage
		out.Storage = &v
	}
	if in.ServiceAccountGrants != nil {
		out.ServiceAccountGrants = make([]ServiceAccountGrant, len(in.ServiceAccountGrants))
		for i, g := range in.ServiceAccountGrants {
			g.Scopes = append([]string(nil), g.Scopes...)
			out.ServiceAccountGrants[i] = g
		}
	}
}

// DeepCopyInto copies the receiver into out.
func (in *MCPUpstreamStatus) DeepCopyInto(out *MCPUpstreamStatus) {
	*out = *in
	out.Conditions = copyConditions(in.Conditions)
}

// DeepCopyInto copies the receiver into out.
func (in *MCPUpstream) DeepCopyInto(out *MCPUpstream) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
	in.Status.DeepCopyInto(&out.Status)
}

// DeepCopy returns a deep copy.
func (in *MCPUpstream) DeepCopy() *MCPUpstream {
	if in == nil {
		return nil
	}
	out := new(MCPUpstream)
	in.DeepCopyInto(out)
	return out
}

// DeepCopyObject implements runtime.Object.
func (in *MCPUpstream) DeepCopyObject() runtime.Object { return in.DeepCopy() }

// DeepCopyInto copies the receiver into out.
func (in *MCPUpstreamList) DeepCopyInto(out *MCPUpstreamList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		out.Items = make([]MCPUpstream, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

// DeepCopy returns a deep copy.
func (in *MCPUpstreamList) DeepCopy() *MCPUpstreamList {
	if in == nil {
		return nil
	}
	out := new(MCPUpstreamList)
	in.DeepCopyInto(out)
	return out
}

// DeepCopyObject implements runtime.Object.
func (in *MCPUpstreamList) DeepCopyObject() runtime.Object { return in.DeepCopy() }

// DeepCopyInto copies the receiver into out.
func (in *AccessRequestSpec) DeepCopyInto(out *AccessRequestSpec) {
	*out = *in
	if in.Hidden != nil {
		out.Hidden = append([]string(nil), in.Hidden...)
	}
	if in.Reasons != nil {
		out.Reasons = append([]string(nil), in.Reasons...)
	}
}

// DeepCopyInto copies the receiver into out.
func (in *AccessRequest) DeepCopyInto(out *AccessRequest) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
}

// DeepCopy returns a copy.
func (in *AccessRequest) DeepCopy() *AccessRequest {
	if in == nil {
		return nil
	}
	out := new(AccessRequest)
	in.DeepCopyInto(out)
	return out
}

// DeepCopyObject implements runtime.Object.
func (in *AccessRequest) DeepCopyObject() runtime.Object { return in.DeepCopy() }

// DeepCopyInto copies the receiver into out.
func (in *AccessRequestList) DeepCopyInto(out *AccessRequestList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		out.Items = make([]AccessRequest, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

// DeepCopy returns a copy.
func (in *AccessRequestList) DeepCopy() *AccessRequestList {
	if in == nil {
		return nil
	}
	out := new(AccessRequestList)
	in.DeepCopyInto(out)
	return out
}

// DeepCopyObject implements runtime.Object.
func (in *AccessRequestList) DeepCopyObject() runtime.Object { return in.DeepCopy() }
