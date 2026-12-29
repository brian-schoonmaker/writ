package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Condition type and reasons.
const (
	ConditionReady = "Ready"

	ReasonCompiled           = "Compiled"
	ReasonCompileFailed      = "CompileFailed"
	ReasonNotDefault         = "NotDefault"
	ReasonGatewayAvailable   = "GatewayAvailable"
	ReasonGatewayProgressing = "GatewayProgressing"
	ReasonNotInPolicy        = "NotInPolicy"
)

// DefaultPolicyName is the only WritPolicy the controller serves.
const DefaultPolicyName = "default"

// UpstreamPolicy is per-upstream policy settings. It mirrors the "upstreams"
// entries of policies/writ/data.json.
type UpstreamPolicy struct {
	// Mode is readwrite (default) or readonly.
	Mode string `json:"mode,omitempty"`
	// Environments maps opaque environment IDs (e.g. Render's evm-…) to names.
	Environments map[string]string `json:"environments,omitempty"`
	// ProtectedEnvironments lists environment names (or IDs) where destructive
	// tools are denied or need approval.
	ProtectedEnvironments []string `json:"protectedEnvironments,omitempty"`
	// ProtectedAction is deny (default) or approve.
	ProtectedAction string `json:"protectedAction,omitempty"`
	// ApprovalClasses lists tool classes (e.g. destructive) a person must
	// approve, whatever the call touches.
	ApprovalClasses []string `json:"approvalClasses,omitempty"`
	// ApprovalTimeoutSeconds is how long a call waits for approval (1–3600).
	ApprovalTimeoutSeconds *int32 `json:"approvalTimeoutSeconds,omitempty"`
}

// WritPolicySpec is the policy data every gateway in the cluster enforces,
// combined with Writ's Rego rules into an OPA bundle by the controller.
type WritPolicySpec struct {
	// AllowAnonymous allows calls without a Writ agent token. Defaults to
	// false: clusters should require identity.
	AllowAnonymous bool `json:"allowAnonymous,omitempty"`
	// DefaultMode applies to upstreams listed without a mode. Calls to
	// upstreams that aren't listed are denied.
	DefaultMode string `json:"defaultMode,omitempty"`
	// Upstreams holds settings per upstream, keyed by MCPUpstream name.
	Upstreams map[string]UpstreamPolicy `json:"upstreams,omitempty"`
	// Approvers says who may approve calls on the approvals site, keyed by
	// MCPUpstream name ("*" for all): emails ("bob@example.com") or domains
	// ("@example.com"). With no entry, nobody can approve there.
	Approvers map[string][]string `json:"approvers,omitempty"`
}

// WritPolicyStatus reports whether the policy compiled and is being served.
type WritPolicyStatus struct {
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// BundleRevision is the revision of the bundle gateways are served.
	BundleRevision string             `json:"bundleRevision,omitempty"`
	Conditions     []metav1.Condition `json:"conditions,omitempty"`
}

// WritPolicy is the cluster's agent policy. Only the object named "default"
// is served; any other is reported as not in effect.
type WritPolicy struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   WritPolicySpec   `json:"spec,omitempty"`
	Status WritPolicyStatus `json:"status,omitempty"`
}

// WritPolicyList is a list of WritPolicy.
type WritPolicyList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []WritPolicy `json:"items"`
}

// SecretKeyRef names a key in a Secret in the MCPUpstream's namespace.
type SecretKeyRef struct {
	Name string `json:"name"`
	Key  string `json:"key"`
}

// GatewayStorage describes the volume a gateway keeps its files on. The claim
// outlives the MCPUpstream, so deleting a gateway doesn't delete its records.
type GatewayStorage struct {
	// Size of the claim, e.g. 10Gi. It can grow if the storage class allows.
	Size string `json:"size"`
	// StorageClassName, or the cluster's default class if empty.
	StorageClassName string `json:"storageClassName,omitempty"`
}

// AgentLimits says how much each agent may ask of a gateway, counted per person
// it acts for. Each replica counts for itself. Zero is no limit.
type AgentLimits struct {
	// CallsPerMinute an agent may make (default 300).
	CallsPerMinute *int32 `json:"callsPerMinute,omitempty"`
	// WaitingApprovals is how many of its calls may wait for approval
	// (default 10).
	WaitingApprovals *int32 `json:"waitingApprovals,omitempty"`
}

// MCPUpstreamSpec describes an MCP server to put behind a Writ gateway.
type MCPUpstreamSpec struct {
	// URL is the upstream's streamable HTTP endpoint. Optional with the
	// render preset (defaults to https://mcp.render.com/mcp).
	URL string `json:"url,omitempty"`
	// Preset selects an adapter: "" (generic) or "render".
	Preset string `json:"preset,omitempty"`
	// CredentialsSecretRef is the upstream credential the gateway sends as a
	// bearer token. Agents never see it.
	CredentialsSecretRef *SecretKeyRef `json:"credentialsSecretRef,omitempty"`
	// ToolClasses says what tools do (read, write, or destructive), by name,
	// over what the server says. Tools nobody describes are denied.
	ToolClasses map[string]string `json:"toolClasses,omitempty"`
	// ToolsConfigMap names a ConfigMap whose tools.json has the accepted tool
	// definitions (writ tools export). Other tools are held. Without it, the
	// gateway accepts what the server offers at its first start, and forgets
	// that with the pod unless it has storage.
	ToolsConfigMap string `json:"toolsConfigMap,omitempty"`
	// AgentLimits says how much each agent may ask of the gateway.
	AgentLimits *AgentLimits `json:"agentLimits,omitempty"`
	// Replicas of the gateway Deployment (default 1).
	Replicas *int32 `json:"replicas,omitempty"`
	// Storage keeps the gateway's audit log, keys, and issued tokens on a
	// PersistentVolumeClaim. Without it they go when the pod does. It allows
	// one replica: the files have one writer.
	Storage *GatewayStorage `json:"storage,omitempty"`
	// ServiceAccountGrants lets workloads exchange ServiceAccount tokens for
	// Writ tokens at the gateway's /token endpoint.
	ServiceAccountGrants []ServiceAccountGrant `json:"serviceAccountGrants,omitempty"`
}

// MCPUpstreamStatus reports the gateway the controller runs for it.
type MCPUpstreamStatus struct {
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// Endpoint is the in-cluster MCP URL agents connect to.
	Endpoint          string             `json:"endpoint,omitempty"`
	AvailableReplicas int32              `json:"availableReplicas,omitempty"`
	Conditions        []metav1.Condition `json:"conditions,omitempty"`
}

// MCPUpstream is an MCP server that agents reach through a Writ gateway. The
// controller runs a gateway Deployment and Service for each one.
type MCPUpstream struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   MCPUpstreamSpec   `json:"spec,omitempty"`
	Status MCPUpstreamStatus `json:"status,omitempty"`
}

// MCPUpstreamList is a list of MCPUpstream.
type MCPUpstreamList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []MCPUpstream `json:"items"`
}

// ServiceAccountGrant lets a Kubernetes ServiceAccount exchange its token for
// a Writ token (RFC 8693) with the given scopes.
type ServiceAccountGrant struct {
	// Namespace of the ServiceAccount; defaults to the MCPUpstream's.
	Namespace      string `json:"namespace,omitempty"`
	ServiceAccount string `json:"serviceAccount"`
	// OnBehalfOf is the person the workload acts for, as an email or user name.
	// They can't approve its calls. Without it, calls that need approval are
	// denied.
	OnBehalfOf string `json:"onBehalfOf,omitempty"`
	// Scopes are the most a token may allow, such as render:read or
	// render/list_logs@staging (identity.ParseScope).
	Scopes []string `json:"scopes"`
}

// AccessRequest phases.
const (
	PhasePending  = "Pending"
	PhaseApproved = "Approved"
	PhaseDenied   = "Denied"
	PhaseExpired  = "Expired"
	PhaseCanceled = "Canceled"
)

// AccessRequestSpec is the call awaiting approval, written by the gateway
// that holds it. Immutable (CRD validation).
type AccessRequestSpec struct {
	Upstream   string   `json:"upstream"`
	Tool       string   `json:"tool"`
	Class      string   `json:"class,omitempty"`
	Args       string   `json:"args,omitempty"`      // JSON, except for the values in Hidden
	Hidden     []string `json:"hidden,omitempty"`    // paths in Args left out because they look like secrets
	Resources  string   `json:"resources,omitempty"` // resolved targets, JSON
	Reasons    []string `json:"reasons,omitempty"`
	Agent      string   `json:"agent,omitempty"`
	OnBehalfOf string   `json:"onBehalfOf,omitempty"`
	Client     string   `json:"client,omitempty"`
	Expires    string   `json:"expires"` // RFC 3339
}

// AccessRequestStatus is the outcome. Only the approvals site may set
// Approved or Denied, and only the gateway Expired or Canceled (admission
// policy writ-accessrequests); once it leaves Pending it never changes.
type AccessRequestStatus struct {
	Phase      string `json:"phase,omitempty"`
	Approver   string `json:"approver,omitempty"`
	Via        string `json:"via,omitempty"`
	Comment    string `json:"comment,omitempty"`
	ResolvedAt string `json:"resolvedAt,omitempty"`
}

// AccessRequest is a tool call waiting for a human, created by a gateway
// when policy requires approval and decided on the approvals site.
type AccessRequest struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   AccessRequestSpec   `json:"spec,omitempty"`
	Status AccessRequestStatus `json:"status,omitempty"`
}

// AccessRequestList is a list of AccessRequest.
type AccessRequestList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []AccessRequest `json:"items"`
}
