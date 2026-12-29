package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	v1 "github.com/brian-schoonmaker/writ/api/v1alpha1"
	"github.com/brian-schoonmaker/writ/internal/toolpin"
)

// Gateway pod ports. The admin listener binds to the pod's loopback only:
// operators reach it with `kubectl port-forward` (which needs RBAC on
// pods/portforward), never through the Service.
const (
	gatewayMCPPort   = 8080
	gatewayAdminPort = 9090
)

// UpstreamReconciler runs a Writ gateway (Deployment, Service) for
// each MCPUpstream. The objects are owned by the MCPUpstream, so deleting it
// deletes them.
type UpstreamReconciler struct {
	client.Client
	// Image is the gateway image, e.g. writ:dev.
	Image string
	// BundleURL is where gateways fetch the policy bundle (this controller's
	// bundle service), e.g. https://writ-controller.writ-system.svc:8181.
	BundleURL string
	// Trust is the certificate (PEM) gateways recognize that service by.
	Trust string
}

// Reconcile implements reconcile.Reconciler.
func (r *UpstreamReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var up v1.MCPUpstream
	if err := r.Get(ctx, req.NamespacedName, &up); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	name := GatewayName(up.Name)

	grants, err := Grants(&up)
	if err != nil {
		return ctrl.Result{}, err
	}

	// The gateway's own identity rather than the namespace's default
	// ServiceAccount. Token exchange needs no RBAC (service account issuer
	// discovery is readable by every ServiceAccount); approvals need the
	// writ-gateway role below, in this namespace only.
	sa := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: up.Namespace}}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, sa, func() error {
		sa.Labels = labels(up.Name)
		return controllerutil.SetControllerReference(&up, sa, r.Scheme())
	}); err != nil {
		return ctrl.Result{}, fmt.Errorf("serviceaccount: %w", err)
	}

	// AccessRequests in this namespace only: create, read, and mark them
	// Pending/Expired/Canceled. Approving is reserved for the approvals site
	// by the writ-accessrequests admission policy.
	rb := &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: up.Namespace}}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, rb, func() error {
		rb.Labels = labels(up.Name)
		rb.RoleRef = rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: GatewayClusterRole}
		rb.Subjects = []rbacv1.Subject{{Kind: rbacv1.ServiceAccountKind, Name: name, Namespace: up.Namespace}}
		return controllerutil.SetControllerReference(&up, rb, r.Scheme())
	}); err != nil {
		return ctrl.Result{}, fmt.Errorf("rolebinding: %w", err)
	}

	if err := r.ensureStorage(ctx, &up); err != nil {
		return ctrl.Result{}, fmt.Errorf("storage: %w", err)
	}

	dep := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: up.Namespace}}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, dep, func() error {
		r.mutateDeployment(&up, dep)
		setConfig(&dep.Spec.Template, map[string]string{"opa.yaml": OPAConfig(r.BundleURL), TrustKey: r.Trust, "grants.json": grants})
		return controllerutil.SetControllerReference(&up, dep, r.Scheme())
	}); err != nil {
		return ctrl.Result{}, fmt.Errorf("deployment: %w", err)
	}

	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: up.Namespace}}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, svc, func() error {
		svc.Labels = labels(up.Name)
		svc.Spec.Selector = selector(up.Name)
		// MCP sessions live in one gateway pod's memory: keep each client on
		// the pod that created its session (replicas > 1, rollouts).
		svc.Spec.SessionAffinity = corev1.ServiceAffinityClientIP
		svc.Spec.Ports = []corev1.ServicePort{{
			Name: "mcp", Port: gatewayMCPPort, TargetPort: intstr.FromString("mcp"), Protocol: corev1.ProtocolTCP,
		}}
		return controllerutil.SetControllerReference(&up, svc, r.Scheme())
	}); err != nil {
		return ctrl.Result{}, fmt.Errorf("service: %w", err)
	}

	// Status follows the Deployment and the policy.
	listed, err := r.listed(ctx, up.Name)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("policy: %w", err)
	}
	up.Status.ObservedGeneration = up.Generation
	up.Status.Endpoint = fmt.Sprintf("http://%s.%s.svc:%d/mcp", name, up.Namespace, gatewayMCPPort)
	up.Status.AvailableReplicas = dep.Status.AvailableReplicas
	cond := metav1.Condition{
		Type: v1.ConditionReady, Status: metav1.ConditionFalse, Reason: v1.ReasonGatewayProgressing,
		Message: "waiting for the gateway to load its policy bundle and reach the upstream", ObservedGeneration: up.Generation,
	}
	if dep.Status.AvailableReplicas > 0 {
		cond.Status, cond.Reason = metav1.ConditionTrue, v1.ReasonGatewayAvailable
		cond.Message = fmt.Sprintf("%d gateway replica(s) available", dep.Status.AvailableReplicas)
	}
	if !listed { // running or not, it's of no use to agents
		cond.Status, cond.Reason = metav1.ConditionFalse, v1.ReasonNotInPolicy
		cond.Message = fmt.Sprintf("every call is denied: add %q under upstreams in the WritPolicy named %q", up.Name, v1.DefaultPolicyName)
	}
	meta.SetStatusCondition(&up.Status.Conditions, cond)
	return ctrl.Result{}, r.Status().Update(ctx, &up)
}

// listed reports whether the policy in effect lists an upstream. It denies
// every call to one it doesn't, and so does having no policy.
func (r *UpstreamReconciler) listed(ctx context.Context, upstream string) (bool, error) {
	var p v1.WritPolicy
	if err := r.Get(ctx, types.NamespacedName{Name: v1.DefaultPolicyName}, &p); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	_, ok := p.Spec.Upstreams[upstream]
	return ok, nil
}

// everyUpstream asks for all MCPUpstreams to be reconciled.
func (r *UpstreamReconciler) everyUpstream(ctx context.Context, _ client.Object) []reconcile.Request {
	var ups v1.MCPUpstreamList
	if err := r.List(ctx, &ups); err != nil {
		log.FromContext(ctx).Error(err, "list MCPUpstreams after a policy change")
		return nil
	}
	reqs := make([]reconcile.Request, 0, len(ups.Items))
	for i := range ups.Items {
		reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&ups.Items[i])})
	}
	return reqs
}

// ensureStorage creates the claim for a gateway's files, or grows it. The
// claim has no owner, so the audit log outlives the MCPUpstream; an upstream
// made again under the same name continues it.
func (r *UpstreamReconciler) ensureStorage(ctx context.Context, up *v1.MCPUpstream) error {
	if up.Spec.Storage == nil {
		return nil
	}
	size, err := resource.ParseQuantity(up.Spec.Storage.Size)
	if err != nil {
		return err
	}
	pvc := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: GatewayName(up.Name), Namespace: up.Namespace}}
	_, err = controllerutil.CreateOrUpdate(ctx, r.Client, pvc, func() error {
		if pvc.CreationTimestamp.IsZero() {
			pvc.Labels = labels(up.Name)
			pvc.Spec.AccessModes = []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}
			if class := up.Spec.Storage.StorageClassName; class != "" {
				pvc.Spec.StorageClassName = &class
			}
		}
		// Claims can't shrink.
		if size.Cmp(pvc.Spec.Resources.Requests[corev1.ResourceStorage]) > 0 {
			pvc.Spec.Resources.Requests = corev1.ResourceList{corev1.ResourceStorage: size}
		}
		return nil
	})
	return err
}

// upstreamCredentialDir is where a gateway pod sees its upstream credential.
const upstreamCredentialDir = "/etc/writ-upstream" //nolint:gosec // a mount path, not a credential

// toolsDir is where a gateway pod sees the accepted tool definitions. The
// gateway reads the file again when it checks for changes, so editing the
// ConfigMap needs no restart.
const toolsDir = "/etc/writ-tools"

// GatewayClusterRole is bound in each gateway's namespace
// (deploy/k8s/controller/rbac.yaml).
const GatewayClusterRole = "writ-gateway"

// A gateway's configuration is in annotations on its pod template, and the pod
// sees each as a file. A ConfigMap could reach a new pod with what it had
// before the change, and the gateway reads its configuration only once.
const (
	configDir        = "/etc/writ"
	configAnnotation = "writ.dev/" // and the file's name
)

// setConfig sets the files a gateway's pods start with. Changing one replaces
// the pods.
func setConfig(pod *corev1.PodTemplateSpec, files map[string]string) {
	// Set, don't replace: other annotations (e.g. kubectl rollout restart's
	// restartedAt) must survive reconciles.
	if pod.Annotations == nil {
		pod.Annotations = map[string]string{}
	}
	delete(pod.Annotations, "writ.dev/config-hash") // from 0.1.2 and before
	volume := &corev1.DownwardAPIVolumeSource{}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		pod.Annotations[configAnnotation+name] = files[name]
		volume.Items = append(volume.Items, corev1.DownwardAPIVolumeFile{Path: name, FieldRef: &corev1.ObjectFieldSelector{
			APIVersion: "v1", FieldPath: "metadata.annotations['" + configAnnotation + name + "']",
		}})
	}
	pod.Spec.Volumes = append(pod.Spec.Volumes, corev1.Volume{Name: "config", VolumeSource: corev1.VolumeSource{DownwardAPI: volume}})
	c := &pod.Spec.Containers[0]
	c.VolumeMounts = append(c.VolumeMounts, corev1.VolumeMount{Name: "config", MountPath: configDir, ReadOnly: true})
}

// GatewayName is the name of the objects the controller creates for an
// MCPUpstream.
func GatewayName(upstream string) string { return "writ-gw-" + upstream }

// Grants renders the MCPUpstream's ServiceAccount grants for the gateway's
// token exchange, defaulting each namespace to the MCPUpstream's.
func Grants(up *v1.MCPUpstream) (string, error) {
	out := make([]map[string]any, 0, len(up.Spec.ServiceAccountGrants))
	for _, g := range up.Spec.ServiceAccountGrants {
		ns := g.Namespace
		if ns == "" {
			ns = up.Namespace
		}
		grant := map[string]any{"namespace": ns, "serviceAccount": g.ServiceAccount, "scopes": g.Scopes}
		if g.OnBehalfOf != "" {
			grant["onBehalfOf"] = g.OnBehalfOf
		}
		out = append(out, grant)
	}
	b, err := json.MarshalIndent(out, "", "  ")
	return string(b), err
}

// OPAConfig is the gateways' OPA configuration: the same format as
// deploy/opa/docker.yaml, pointing at the controller's bundle service and
// trusting its certificate only.
func OPAConfig(bundleURL string) string {
	return fmt.Sprintf(`services:
  policy:
    url: %s
    tls: {ca_cert: `+configDir+`/`+TrustKey+`}
bundles:
  writ:
    service: policy
    resource: bundle.tar.gz
    polling:
      min_delay_seconds: 1
      max_delay_seconds: 2
`, bundleURL)
}

func labels(upstream string) map[string]string {
	return map[string]string{
		"app.kubernetes.io/name":       "writ-gateway",
		"app.kubernetes.io/instance":   upstream,
		"app.kubernetes.io/managed-by": "writ-controller",
	}
}

func selector(upstream string) map[string]string {
	return map[string]string{"app.kubernetes.io/name": "writ-gateway", "app.kubernetes.io/instance": upstream}
}

func (r *UpstreamReconciler) mutateDeployment(up *v1.MCPUpstream, dep *appsv1.Deployment) {
	replicas := int32(1)
	if up.Spec.Replicas != nil {
		replicas = *up.Spec.Replicas
	}
	args := []string{
		"serve",
		fmt.Sprintf("-listen=:%d", gatewayMCPPort),
		"-upstream-name=" + up.Name,
		fmt.Sprintf("-admin-listen=127.0.0.1:%d", gatewayAdminPort),
		"-audit-db=/data/audit.db",
		"-identity-dir=/data",
		"-policy-config=" + configDir + "/opa.yaml",
		"-k8s-approvals",
	}
	if len(up.Spec.ServiceAccountGrants) > 0 {
		args = append(args, "-k8s-token-exchange="+configDir+"/grants.json")
	}
	if up.Spec.Preset != "" {
		args = append(args, "-upstream-preset="+up.Spec.Preset)
	}
	if up.Spec.URL != "" {
		args = append(args, "-upstream-url="+up.Spec.URL)
	}
	// Sorted, so the pod template only changes when the classes do.
	for _, name := range slices.Sorted(maps.Keys(up.Spec.ToolClasses)) {
		args = append(args, "-upstream-tool-class="+name+"="+up.Spec.ToolClasses[name])
	}
	if l := up.Spec.AgentLimits; l != nil {
		if l.CallsPerMinute != nil {
			args = append(args, fmt.Sprintf("-agent-calls-per-minute=%d", *l.CallsPerMinute))
		}
		if l.WaitingApprovals != nil {
			args = append(args, fmt.Sprintf("-agent-waiting-approvals=%d", *l.WaitingApprovals))
		}
	}
	// The upstream credential is a file from the Secret, not an environment
	// variable: kubelet updates mounted Secrets in place, and the gateway
	// re-reads the file, so rotating the Secret rotates the credential
	// without restarting the gateway.
	mounts := []corev1.VolumeMount{
		{Name: "data", MountPath: "/data"},
	}
	data := corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}
	strategy := appsv1.DeploymentStrategy{Type: appsv1.RollingUpdateDeploymentStrategyType}
	if up.Spec.Storage != nil {
		data = corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: GatewayName(up.Name)}}
		// The old pod has to stop before a new one opens the same files.
		strategy = appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType}
	}
	volumes := []corev1.Volume{
		{Name: "data", VolumeSource: data},
	}
	if ref := up.Spec.CredentialsSecretRef; ref != nil {
		args = append(args, "-upstream-token-file="+upstreamCredentialDir+"/token")
		mounts = append(mounts, corev1.VolumeMount{Name: "upstream-credential", MountPath: upstreamCredentialDir, ReadOnly: true})
		mode := int32(0o440)
		volumes = append(volumes, corev1.Volume{Name: "upstream-credential", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{
			SecretName: ref.Name, Items: []corev1.KeyToPath{{Key: ref.Key, Path: "token"}}, DefaultMode: &mode,
		}}})
	}

	if name := up.Spec.ToolsConfigMap; name != "" {
		args = append(args, "-tools-file="+toolsDir+"/"+toolpin.FileName)
		mounts = append(mounts, corev1.VolumeMount{Name: "tools", MountPath: toolsDir, ReadOnly: true})
		volumes = append(volumes, corev1.Volume{Name: "tools", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
			LocalObjectReference: corev1.LocalObjectReference{Name: name},
		}}})
	}

	noEscalation, readOnly, nonRoot, gid := false, true, true, int64(65532)
	dep.Labels = labels(up.Name)
	dep.Spec.Replicas = &replicas
	if dep.Spec.Strategy.Type != strategy.Type { // keep the defaults the API server filled in
		dep.Spec.Strategy = strategy
	}
	dep.Spec.Selector = &metav1.LabelSelector{MatchLabels: selector(up.Name)}
	dep.Spec.Template.Labels = labels(up.Name)
	dep.Spec.Template.Spec = corev1.PodSpec{
		ServiceAccountName: GatewayName(up.Name),
		SecurityContext: &corev1.PodSecurityContext{
			RunAsNonRoot:   &nonRoot,
			SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
			// The image's group: mounted Secret files (mode 0440) are
			// readable by the gateway and no one else.
			FSGroup: &gid,
		},
		Containers: []corev1.Container{{
			Name:            "gateway",
			Image:           r.Image,
			ImagePullPolicy: corev1.PullIfNotPresent,
			Command:         []string{"writ"},
			Args:            args,
			Ports:           []corev1.ContainerPort{{Name: "mcp", ContainerPort: gatewayMCPPort, Protocol: corev1.ProtocolTCP}},
			ReadinessProbe: &corev1.Probe{
				ProbeHandler:  corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/healthz", Port: intstr.FromString("mcp")}},
				PeriodSeconds: 2,
			},
			SecurityContext: &corev1.SecurityContext{
				AllowPrivilegeEscalation: &noEscalation,
				ReadOnlyRootFilesystem:   &readOnly,
				Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
			},
			Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{
				corev1.ResourceCPU: resource.MustParse("50m"), corev1.ResourceMemory: resource.MustParse("64Mi"),
			}},
			VolumeMounts: mounts,
		}},
		Volumes: volumes,
	}
}

// SetupWithManager registers the reconciler; changes to the objects it owns
// (e.g. the Deployment becoming available) and to policies re-trigger it.
func (r *UpstreamReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&v1.MCPUpstream{}).
		Owns(&appsv1.Deployment{}).
		Owns(&corev1.Service{}).
		Owns(&corev1.ServiceAccount{}).
		Owns(&rbacv1.RoleBinding{}).
		Watches(&v1.WritPolicy{}, handler.EnqueueRequestsFromMapFunc(r.everyUpstream), builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Named("mcpupstream").
		Complete(r)
}
