package controller_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	v1 "github.com/brian-schoonmaker/writ/api/v1alpha1"
	"github.com/brian-schoonmaker/writ/internal/controller"
	"github.com/brian-schoonmaker/writ/internal/policy"
)

func newClient(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	s := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	if err := v1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	return fake.NewClientBuilder().WithScheme(s).WithObjects(objs...).
		WithStatusSubresource(&v1.WritPolicy{}, &v1.MCPUpstream{}).Build()
}

func ptr[T any](v T) *T { return &v }

func TestPolicyData(t *testing.T) {
	got := controller.PolicyData(v1.WritPolicySpec{
		AllowAnonymous: true,
		Upstreams: map[string]v1.UpstreamPolicy{"render": {
			Mode: "readonly", Environments: map[string]string{"evm-p": "production"},
			ProtectedEnvironments: []string{"production"}, ProtectedAction: "approve", ApprovalTimeoutSeconds: ptr(int32(30)),
			ApprovalClasses: []string{"destructive"},
		}},
		Approvers: map[string][]string{"render": {"@example.com"}},
	})
	if a := got["approvers"].(map[string][]string); len(a["render"]) != 1 || a["render"][0] != "@example.com" {
		t.Errorf("approvers: %v", got["approvers"])
	}
	if got["allow_anonymous"] != true || got["default_mode"] != "readwrite" {
		t.Errorf("top level: %v", got)
	}
	r := got["upstreams"].(map[string]any)["render"].(map[string]any)
	if r["mode"] != "readonly" || r["protected_action"] != "approve" || r["approval_timeout_seconds"] != int32(30) {
		t.Errorf("render: %v", r)
	}
	if c, _ := r["approval_classes"].([]string); len(c) != 1 || c[0] != "destructive" {
		t.Errorf("approval classes: %v", r)
	}
}

// enforce runs a bundle in OPA, as a gateway would.
func enforce(t *testing.T, tarball []byte) *policy.OPA {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bundle.tar.gz")
	if err := os.WriteFile(path, tarball, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	engine, err := policy.NewOPA(ctx, []byte("bundles:\n  writ:\n    resource: file://"+path+"\n"), "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { engine.Close(context.Background()) })
	return engine
}

// A bundle built from a WritPolicy is enforced by real OPA.
func TestBundleFromPolicyIsEnforced(t *testing.T) {
	tarball, rev, err := controller.BuildBundle(v1.WritPolicySpec{
		AllowAnonymous: true,
		Upstreams:      map[string]v1.UpstreamPolicy{"render": {Mode: "readonly"}},
	})
	if err != nil || len(rev) != 12 {
		t.Fatalf("build: %v rev=%q", err, rev)
	}
	engine := enforce(t, tarball)

	in := policy.Input{Upstream: "render", Tool: policy.ToolInput{Name: "trigger_deploy", Class: policy.Destructive}}
	d, _ := engine.Decide(t.Context(), in)
	if d.Allow || !strings.Contains(strings.Join(d.Reasons, " "), "read-only") || d.Revision != rev {
		t.Fatalf("decision %+v", d)
	}
	in.Tool = policy.ToolInput{Name: "list_services", Class: policy.Read}
	if d, _ := engine.Decide(t.Context(), in); !d.Allow {
		t.Fatalf("read denied: %+v", d)
	}
}

// Whatever the operator's policy protects, the default mustn't be laxer.
func TestDefaultBundleDeniesEverything(t *testing.T) {
	tarball, _, err := controller.BuildBundle(v1.WritPolicySpec{})
	if err != nil {
		t.Fatal(err)
	}
	engine := enforce(t, tarball)
	d, _ := engine.Decide(t.Context(), policy.Input{Upstream: "render", Tool: policy.ToolInput{Name: "list_services", Class: policy.Read}})
	if d.Allow {
		t.Fatal("the built-in default must deny anonymous calls")
	}
	agent := &policy.Agent{ID: "bot", TokenID: "tok_1", Scopes: []string{"*"}}
	d, _ = engine.Decide(t.Context(), policy.Input{Upstream: "render", Agent: agent, Tool: policy.ToolInput{Name: "list_services", Class: policy.Read}})
	if d.Allow || d.RequireApproval || !strings.Contains(strings.Join(d.Reasons, " "), `don't list upstream "render"`) {
		t.Fatalf("with a token: %+v", d)
	}
}

func reconcilePolicy(t *testing.T, r *controller.PolicyReconciler, name string) {
	t.Helper()
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: name}}); err != nil {
		t.Fatalf("reconcile %s: %v", name, err)
	}
}

func readyCondition(t *testing.T, c client.Client, name string) *metav1.Condition {
	t.Helper()
	var p v1.WritPolicy
	if err := c.Get(context.Background(), types.NamespacedName{Name: name}, &p); err != nil {
		t.Fatal(err)
	}
	return meta.FindStatusCondition(p.Status.Conditions, v1.ConditionReady)
}

func TestPolicyReconciler(t *testing.T) {
	def := &v1.WritPolicy{ObjectMeta: metav1.ObjectMeta{Name: "default", Generation: 1}, Spec: v1.WritPolicySpec{AllowAnonymous: true}}
	other := &v1.WritPolicy{ObjectMeta: metav1.ObjectMeta{Name: "staging-only", Generation: 1}}
	c := newClient(t, def, other)
	store := &controller.BundleStore{}
	r := &controller.PolicyReconciler{Client: c, Store: store}

	reconcilePolicy(t, r, "default")
	cond := readyCondition(t, c, "default")
	if cond == nil || cond.Status != metav1.ConditionTrue || cond.Reason != v1.ReasonCompiled || store.Revision() == "" {
		t.Fatalf("default: %+v rev=%q", cond, store.Revision())
	}
	good := store.Revision()

	reconcilePolicy(t, r, "staging-only")
	if cond := readyCondition(t, c, "staging-only"); cond.Status != metav1.ConditionFalse || cond.Reason != v1.ReasonNotDefault {
		t.Errorf("non-default: %+v", cond)
	}
	if store.Revision() != good {
		t.Error("a non-default policy changed the served bundle")
	}

	// A build failure keeps the last good bundle and says so.
	r.Build = func(v1.WritPolicySpec) ([]byte, string, error) { return nil, "", errors.New("boom") }
	reconcilePolicy(t, r, "default")
	cond = readyCondition(t, c, "default")
	if cond.Status != metav1.ConditionFalse || cond.Reason != v1.ReasonCompileFailed || !strings.Contains(cond.Message, "last good bundle") || store.Revision() != good {
		t.Fatalf("compile failure: %+v rev=%q", cond, store.Revision())
	}

	// Deleting the default policy falls back to the built-in default.
	r.Build = nil
	if err := c.Delete(context.Background(), def); err != nil {
		t.Fatal(err)
	}
	reconcilePolicy(t, r, "default")
	_, builtinRev, _ := controller.BuildBundle(v1.WritPolicySpec{})
	if store.Revision() != builtinRev {
		t.Errorf("after delete: serving %q, want the built-in default %q", store.Revision(), builtinRev)
	}
	if store.Revision() == good || store.Revision() == "" {
		t.Errorf("after delete: revision %q (was %q)", store.Revision(), good)
	}
}

func TestBundleStoreHTTP(t *testing.T) {
	store := &controller.BundleStore{}
	ts := httptest.NewServer(store)
	defer ts.Close()
	resp, _ := http.Get(ts.URL + "/bundle.tar.gz")
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("empty store: %d, want 503", resp.StatusCode)
	}
	store.Set([]byte("tar"), "abc")
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/bundle.tar.gz", nil)
	req.Header.Set("If-None-Match", `"abc"`)
	resp, _ = http.DefaultClient.Do(req)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotModified {
		t.Errorf("unchanged: %d, want 304", resp.StatusCode)
	}
}

// configFiles is what a gateway's pod sees in /etc/writ. All of it comes from
// the pod itself.
func configFiles(t *testing.T, dep *appsv1.Deployment) map[string]string {
	t.Helper()
	files, pod := map[string]string{}, dep.Spec.Template
	for _, v := range pod.Spec.Volumes {
		if v.Name != "config" {
			continue
		}
		for _, item := range v.DownwardAPI.Items {
			name := strings.TrimSuffix(strings.TrimPrefix(item.FieldRef.FieldPath, "metadata.annotations['"), "']")
			files[item.Path] = pod.Annotations[name]
		}
	}
	if !slices.ContainsFunc(pod.Spec.Containers[0].VolumeMounts, func(m corev1.VolumeMount) bool { return m.Name == "config" && m.MountPath == "/etc/writ" }) {
		t.Error("the configuration isn't mounted")
	}
	return files
}

// policyListing is the policy in effect, with these upstreams.
func policyListing(upstreams ...string) *v1.WritPolicy {
	p := &v1.WritPolicy{ObjectMeta: metav1.ObjectMeta{Name: v1.DefaultPolicyName}, Spec: v1.WritPolicySpec{Upstreams: map[string]v1.UpstreamPolicy{}}}
	for _, name := range upstreams {
		p.Spec.Upstreams[name] = v1.UpstreamPolicy{}
	}
	return p
}

// A gateway that runs but denies every call isn't ready, and its status says
// what to do.
func TestUpstreamNotInPolicy(t *testing.T) {
	other := policyListing("render")
	other.Name = "other" // not in effect
	for name, tc := range map[string]struct {
		policies []client.Object
		reason   string
	}{
		"listed":                   {[]client.Object{policyListing("render")}, v1.ReasonGatewayAvailable},
		"a typo":                   {[]client.Object{policyListing("rendr")}, v1.ReasonNotInPolicy},
		"no policy":                {nil, v1.ReasonNotInPolicy},
		"listed in another policy": {[]client.Object{other}, v1.ReasonNotInPolicy},
	} {
		t.Run(name, func(t *testing.T) {
			up := &v1.MCPUpstream{ObjectMeta: metav1.ObjectMeta{Name: "render", Namespace: "demo", UID: "u1"}, Spec: v1.MCPUpstreamSpec{Preset: "render"}}
			dep := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "writ-gw-render", Namespace: "demo"}, Status: appsv1.DeploymentStatus{AvailableReplicas: 1}}
			c := newClient(t, append(tc.policies, up, dep)...)
			r := &controller.UpstreamReconciler{Client: c, Image: "writ:dev", BundleURL: "https://x"}
			key := types.NamespacedName{Name: "render", Namespace: "demo"}
			if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: key}); err != nil {
				t.Fatal(err)
			}
			var got v1.MCPUpstream
			if err := c.Get(t.Context(), key, &got); err != nil {
				t.Fatal(err)
			}
			cond := meta.FindStatusCondition(got.Status.Conditions, v1.ConditionReady)
			if cond.Reason != tc.reason || (cond.Status == metav1.ConditionTrue) != (tc.reason == v1.ReasonGatewayAvailable) || got.Status.AvailableReplicas != 1 {
				t.Errorf("status: %+v", got.Status)
			}
			if tc.reason == v1.ReasonNotInPolicy && !strings.Contains(cond.Message, `add "render" under upstreams`) {
				t.Errorf("message: %s", cond.Message)
			}
		})
	}
}

func TestUpstreamReconciler(t *testing.T) {
	up := &v1.MCPUpstream{
		ObjectMeta: metav1.ObjectMeta{Name: "render", Namespace: "demo", UID: "u1", Generation: 1},
		Spec: v1.MCPUpstreamSpec{
			Preset: "render", URL: "http://rendersim.demo.svc:8091/mcp",
			CredentialsSecretRef: &v1.SecretKeyRef{Name: "render-key", Key: "key"},
		},
	}
	c := newClient(t, up, policyListing("render"))
	r := &controller.UpstreamReconciler{Client: c, Image: "writ:dev", BundleURL: "https://writ-controller.writ-system.svc:8181", Trust: "the certificate"}
	req := ctrl.Request{NamespacedName: types.NamespacedName{Name: "render", Namespace: "demo"}}
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	key := types.NamespacedName{Name: "writ-gw-render", Namespace: "demo"}

	var dep appsv1.Deployment
	if err := c.Get(ctx, key, &dep); err != nil {
		t.Fatal(err)
	}
	if files := configFiles(t, &dep); !strings.Contains(files["opa.yaml"], "url: https://writ-controller.writ-system.svc:8181") || files["ca.crt"] != "the certificate" {
		t.Fatalf("configuration: %q", files)
	}
	ctr := dep.Spec.Template.Spec.Containers[0]
	for _, want := range []string{"-upstream-name=render", "-upstream-preset=render", "-upstream-url=http://rendersim.demo.svc:8091/mcp",
		"-admin-listen=127.0.0.1:9090", "-policy-config=/etc/writ/opa.yaml", "-identity-dir=/data", "-audit-db=/data/audit.db"} {
		if !slices.Contains(ctr.Args, want) {
			t.Errorf("args missing %s: %v", want, ctr.Args)
		}
	}
	// The credential is a mounted file (rotates in place), never an env var.
	if len(ctr.Env) != 0 || !slices.Contains(ctr.Args, "-upstream-token-file=/etc/writ-upstream/token") {
		t.Errorf("credential: env %+v args %v", ctr.Env, ctr.Args)
	}
	var credVol *corev1.Volume
	for i, v := range dep.Spec.Template.Spec.Volumes {
		if v.Name == "upstream-credential" {
			credVol = &dep.Spec.Template.Spec.Volumes[i]
		}
	}
	if credVol == nil || credVol.Secret.SecretName != "render-key" || credVol.Secret.Items[0].Key != "key" || credVol.Secret.Items[0].Path != "token" {
		t.Errorf("credential volume: %+v", credVol)
	}
	for _, m := range ctr.VolumeMounts {
		if m.Name == "upstream-credential" && (m.SubPath != "" || !m.ReadOnly) {
			t.Errorf("credential mount must be read-only and not subPath (subPath mounts never update): %+v", m)
		}
	}
	if sc := ctr.SecurityContext; sc == nil || !*sc.ReadOnlyRootFilesystem || *sc.AllowPrivilegeEscalation || sc.Capabilities.Drop[0] != "ALL" {
		t.Errorf("security context: %+v", sc)
	}
	if len(dep.OwnerReferences) != 1 || dep.OwnerReferences[0].Name != "render" || !*dep.OwnerReferences[0].Controller {
		t.Errorf("owner refs: %+v", dep.OwnerReferences)
	}
	var svc corev1.Service
	if err := c.Get(ctx, key, &svc); err != nil || len(svc.Spec.Ports) != 1 || svc.Spec.Ports[0].Port != 8080 {
		t.Fatalf("service: %v %+v (the admin port must not be on the Service)", err, svc.Spec.Ports)
	}
	if svc.Spec.SessionAffinity != corev1.ServiceAffinityClientIP {
		t.Errorf("service session affinity %q: MCP sessions are pod-local", svc.Spec.SessionAffinity)
	}

	var got v1.MCPUpstream
	_ = c.Get(ctx, req.NamespacedName, &got)
	cond := meta.FindStatusCondition(got.Status.Conditions, v1.ConditionReady)
	if cond.Status != metav1.ConditionFalse || cond.Reason != v1.ReasonGatewayProgressing || got.Status.Endpoint != "http://writ-gw-render.demo.svc:8080/mcp" {
		t.Fatalf("status before available: %+v endpoint=%q", cond, got.Status.Endpoint)
	}

	// The Deployment becomes available: the next reconcile reports Ready.
	dep.Status.AvailableReplicas = 1
	if err := c.Status().Update(ctx, &dep); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	_ = c.Get(ctx, req.NamespacedName, &got)
	cond = meta.FindStatusCondition(got.Status.Conditions, v1.ConditionReady)
	if cond.Status != metav1.ConditionTrue || cond.Reason != v1.ReasonGatewayAvailable || got.Status.AvailableReplicas != 1 {
		t.Fatalf("status after available: %+v", cond)
	}
}

func TestGenericUpstreamUsesTokenFile(t *testing.T) {
	up := &v1.MCPUpstream{
		ObjectMeta: metav1.ObjectMeta{Name: "fake", Namespace: "demo", UID: "u2"},
		Spec: v1.MCPUpstreamSpec{URL: "http://mcp.demo.svc:8090/mcp", CredentialsSecretRef: &v1.SecretKeyRef{Name: "s", Key: "k"},
			ToolClasses: map[string]string{"search": "read", "purge": "destructive"}, ToolsConfigMap: "fake-tools",
			AgentLimits: &v1.AgentLimits{CallsPerMinute: ptr(int32(0))}},
	}
	c := newClient(t, up)
	r := &controller.UpstreamReconciler{Client: c, Image: "writ:dev", BundleURL: "https://x"}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "fake", Namespace: "demo"}}); err != nil {
		t.Fatal(err)
	}
	var dep appsv1.Deployment
	_ = c.Get(context.Background(), types.NamespacedName{Name: "writ-gw-fake", Namespace: "demo"}, &dep)
	ctr := dep.Spec.Template.Spec.Containers[0]
	if !slices.Contains(ctr.Args, "-upstream-token-file=/etc/writ-upstream/token") || len(ctr.Env) != 0 || slices.ContainsFunc(ctr.Args, func(a string) bool { return strings.HasPrefix(a, "-upstream-preset") }) {
		t.Fatalf("generic upstream args/env: %v %+v", ctr.Args, ctr.Env)
	}
	if i := slices.Index(ctr.Args, "-upstream-tool-class=purge=destructive"); i < 0 || i+1 >= len(ctr.Args) || ctr.Args[i+1] != "-upstream-tool-class=search=read" {
		t.Errorf("tool classes: %v", ctr.Args)
	}
	if !slices.Contains(ctr.Args, "-agent-calls-per-minute=0") || slices.ContainsFunc(ctr.Args, func(a string) bool { return strings.HasPrefix(a, "-agent-waiting-approvals") }) {
		t.Errorf("limits: %v", ctr.Args)
	}
	if !slices.Contains(ctr.Args, "-tools-file=/etc/writ-tools/tools.json") ||
		!slices.ContainsFunc(ctr.VolumeMounts, func(m corev1.VolumeMount) bool { return m.MountPath == "/etc/writ-tools" && m.ReadOnly }) ||
		!slices.ContainsFunc(dep.Spec.Template.Spec.Volumes, func(v corev1.Volume) bool { return v.ConfigMap != nil && v.ConfigMap.Name == "fake-tools" }) {
		t.Errorf("accepted tools: %v %+v", ctr.Args, dep.Spec.Template.Spec.Volumes)
	}
}

func TestUpstreamIdentityAndGrants(t *testing.T) {
	up := &v1.MCPUpstream{
		ObjectMeta: metav1.ObjectMeta{Name: "render", Namespace: "demo", UID: "u3"},
		Spec: v1.MCPUpstreamSpec{Preset: "render", URL: "http://sim:8091/mcp", ServiceAccountGrants: []v1.ServiceAccountGrant{
			{ServiceAccount: "deploy-agent", OnBehalfOf: "alice", Scopes: []string{"render:destructive"}},
			{Namespace: "ci", ServiceAccount: "builder", Scopes: []string{"render:read"}},
		}},
	}
	c := newClient(t, up)
	r := &controller.UpstreamReconciler{Client: c, Image: "writ:dev", BundleURL: "https://x"}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "render", Namespace: "demo"}}); err != nil {
		t.Fatal(err)
	}
	ctx, key := context.Background(), types.NamespacedName{Name: "writ-gw-render", Namespace: "demo"}

	var sa corev1.ServiceAccount
	if err := c.Get(ctx, key, &sa); err != nil || sa.OwnerReferences[0].Name != "render" {
		t.Fatalf("serviceaccount: %v %+v", err, sa.OwnerReferences)
	}
	var dep appsv1.Deployment
	_ = c.Get(ctx, key, &dep)
	var grants []map[string]any
	file := configFiles(t, &dep)["grants.json"]
	if err := json.Unmarshal([]byte(file), &grants); err != nil || len(grants) != 2 ||
		grants[0]["namespace"] != "demo" || grants[1]["namespace"] != "ci" ||
		grants[0]["onBehalfOf"] != "alice" || grants[1]["onBehalfOf"] != nil {
		t.Fatalf("grants: %v %s", err, file)
	}
	spec := dep.Spec.Template.Spec
	if spec.ServiceAccountName != "writ-gw-render" || !slices.Contains(spec.Containers[0].Args, "-k8s-token-exchange=/etc/writ/grants.json") ||
		!slices.Contains(spec.Containers[0].Args, "-k8s-approvals") {
		t.Fatalf("pod spec: sa=%q args=%v", spec.ServiceAccountName, spec.Containers[0].Args)
	}
	// AccessRequests: the namespaced binding to the fixed gateway role.
	var rb rbacv1.RoleBinding
	if err := c.Get(ctx, key, &rb); err != nil || rb.RoleRef.Kind != "ClusterRole" || rb.RoleRef.Name != controller.GatewayClusterRole ||
		len(rb.Subjects) != 1 || rb.Subjects[0].Name != "writ-gw-render" || rb.Subjects[0].Namespace != "demo" || rb.OwnerReferences[0].Name != "render" {
		t.Fatalf("rolebinding: %v %+v", err, rb)
	}
}

// Changing grants changes the pod template, so Kubernetes rolls the gateway.
func TestConfigChangeRollsGateway(t *testing.T) {
	up := &v1.MCPUpstream{
		ObjectMeta: metav1.ObjectMeta{Name: "render", Namespace: "demo", UID: "u4"},
		Spec:       v1.MCPUpstreamSpec{Preset: "render", URL: "http://sim:8091/mcp", ServiceAccountGrants: []v1.ServiceAccountGrant{{ServiceAccount: "a", Scopes: []string{"render:read"}}}},
	}
	c := newClient(t, up)
	r := &controller.UpstreamReconciler{Client: c, Image: "writ:dev", BundleURL: "https://x"}
	ctx, req := context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "render", Namespace: "demo"}}
	template := func() string {
		if _, err := r.Reconcile(ctx, req); err != nil {
			t.Fatal(err)
		}
		var dep appsv1.Deployment
		_ = c.Get(ctx, types.NamespacedName{Name: "writ-gw-render", Namespace: "demo"}, &dep)
		b, err := json.Marshal(dep.Spec.Template)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	before := template()
	if template() != before {
		t.Fatal("the pod template changes by itself")
	}
	var got v1.MCPUpstream
	_ = c.Get(ctx, req.NamespacedName, &got)
	got.Spec.ServiceAccountGrants[0].Scopes = []string{"render:write"}
	if err := c.Update(ctx, &got); err != nil {
		t.Fatal(err)
	}
	if template() == before {
		t.Fatal("changing grants must change the pod template")
	}

	// kubectl rollout restart's annotation survives the next reconcile.
	var dep appsv1.Deployment
	key := types.NamespacedName{Name: "writ-gw-render", Namespace: "demo"}
	_ = c.Get(ctx, key, &dep)
	dep.Spec.Template.Annotations["kubectl.kubernetes.io/restartedAt"] = "2026-11-29T00:00:00Z"
	if err := c.Update(ctx, &dep); err != nil {
		t.Fatal(err)
	}
	template()
	_ = c.Get(ctx, key, &dep)
	if dep.Spec.Template.Annotations["kubectl.kubernetes.io/restartedAt"] == "" {
		t.Fatal("reconcile undid kubectl rollout restart")
	}
}

// With storage, the gateway's files are on a claim that the MCPUpstream
// doesn't own, and only one pod at a time opens them.
func TestStorageOutlivesTheGateway(t *testing.T) {
	up := &v1.MCPUpstream{
		ObjectMeta: metav1.ObjectMeta{Name: "render", Namespace: "demo", UID: "u5"},
		Spec:       v1.MCPUpstreamSpec{Preset: "render", Storage: &v1.GatewayStorage{Size: "1Gi", StorageClassName: "fast"}},
	}
	c := newClient(t, up)
	r := &controller.UpstreamReconciler{Client: c, Image: "writ:dev", BundleURL: "https://x"}
	ctx, req := context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "render", Namespace: "demo"}}
	key := types.NamespacedName{Name: "writ-gw-render", Namespace: "demo"}
	claimWith := func(size string) corev1.PersistentVolumeClaim {
		t.Helper()
		var got v1.MCPUpstream
		_ = c.Get(ctx, req.NamespacedName, &got)
		got.Spec.Storage.Size = size
		if err := c.Update(ctx, &got); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Reconcile(ctx, req); err != nil {
			t.Fatal(err)
		}
		var pvc corev1.PersistentVolumeClaim
		if err := c.Get(ctx, key, &pvc); err != nil {
			t.Fatal(err)
		}
		return pvc
	}

	pvc := claimWith("1Gi")
	if len(pvc.OwnerReferences) != 0 || *pvc.Spec.StorageClassName != "fast" || pvc.Spec.AccessModes[0] != corev1.ReadWriteOnce {
		t.Errorf("claim: %+v", pvc)
	}
	var dep appsv1.Deployment
	_ = c.Get(ctx, key, &dep)
	if v := dep.Spec.Template.Spec.Volumes[0]; v.PersistentVolumeClaim == nil || v.PersistentVolumeClaim.ClaimName != "writ-gw-render" {
		t.Errorf("data volume: %+v", v)
	}
	if dep.Spec.Strategy.Type != appsv1.RecreateDeploymentStrategyType {
		t.Errorf("strategy %q: two pods could write the same files", dep.Spec.Strategy.Type)
	}
	for _, size := range []string{"2Gi", "1Gi"} { // grows, and doesn't shrink
		pvc := claimWith(size)
		if got := pvc.Spec.Resources.Requests.Storage().String(); got != "2Gi" {
			t.Errorf("asked for %s after 1Gi: claim is %s, want 2Gi", size, got)
		}
	}
}

// A restarted controller must not hand running gateways anything but the
// operator's policy.
func TestServesNothingUntilThePolicyIsRead(t *testing.T) {
	def := &v1.WritPolicy{ObjectMeta: metav1.ObjectMeta{Name: "default", Generation: 1}, Spec: v1.WritPolicySpec{Upstreams: map[string]v1.UpstreamPolicy{"render": {}}}}
	_, own, _ := controller.BuildBundle(def.Spec)
	_, builtin, _ := controller.BuildBundle(v1.WritPolicySpec{})
	broken := func(v1.WritPolicySpec) ([]byte, string, error) { return nil, "", errors.New("boom") }
	for name, tc := range map[string]struct {
		client client.Client
		build  func(v1.WritPolicySpec) ([]byte, string, error)
		want   string
	}{
		"a policy":        {newClient(t, def.DeepCopy()), nil, own},
		"no policy":       {newClient(t), nil, builtin},
		"a broken policy": {newClient(t, def.DeepCopy()), broken, ""},
	} {
		t.Run(name, func(t *testing.T) {
			store := &controller.BundleStore{}
			if err := controller.ServeFirst(t.Context(), &controller.PolicyReconciler{Client: tc.client, Store: store, Build: tc.build}); err != nil {
				t.Fatal(err)
			}
			if store.Revision() != tc.want {
				t.Errorf("serving %q, want %q", store.Revision(), tc.want)
			}
		})
	}
}
