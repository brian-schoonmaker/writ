package v1alpha1_test

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	v1 "github.com/brian-schoonmaker/writ/api/v1alpha1"
	"github.com/brian-schoonmaker/writ/internal/identity"
)

// schemaOf loads a CRD manifest and returns its v1alpha1 openAPIV3Schema.
func schemaOf(t *testing.T, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var crd struct {
		Spec struct {
			Versions []struct {
				Name   string `json:"name"`
				Schema struct {
					OpenAPIV3Schema map[string]any `json:"openAPIV3Schema"`
				} `json:"schema"`
			} `json:"versions"`
		} `json:"spec"`
	}
	if err := yaml.Unmarshal(b, &crd); err != nil {
		t.Fatal(err)
	}
	for _, v := range crd.Spec.Versions {
		if v.Name == "v1alpha1" {
			return v.Schema.OpenAPIV3Schema
		}
	}
	t.Fatalf("%s has no v1alpha1 schema", path)
	return nil
}

var conditionType = reflect.TypeFor[metav1.Condition]()

// compare checks that schema s describes Go type typ: same property names
// (from json tags) and compatible types, recursively.
func compare(t *testing.T, where string, typ reflect.Type, s map[string]any) {
	t.Helper()
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	want := map[reflect.Kind]string{
		reflect.String: "string", reflect.Bool: "boolean", reflect.Int32: "integer", reflect.Int64: "integer",
		reflect.Struct: "object", reflect.Map: "object", reflect.Slice: "array",
	}[typ.Kind()]
	if got, _ := s["type"].(string); got != want {
		t.Errorf("%s: schema type %q, Go %s wants %q", where, got, typ, want)
		return
	}
	switch typ.Kind() {
	case reflect.Map:
		ap, _ := s["additionalProperties"].(map[string]any)
		if ap == nil {
			t.Errorf("%s: map needs additionalProperties", where)
			return
		}
		compare(t, where+"[*]", typ.Elem(), ap)
	case reflect.Slice:
		items, _ := s["items"].(map[string]any)
		if items == nil {
			t.Errorf("%s: array needs items", where)
			return
		}
		compare(t, where+"[]", typ.Elem(), items)
	case reflect.Struct:
		if typ == conditionType {
			return // standard metav1.Condition schema
		}
		props, _ := s["properties"].(map[string]any)
		goFields := map[string]reflect.Type{}
		for i := range typ.NumField() {
			f := typ.Field(i)
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if name == "" || name == "-" {
				continue // inline TypeMeta/ObjectMeta are checked at the top level
			}
			goFields[name] = f.Type
		}
		var missing, extra []string
		for name, ft := range goFields {
			ps, ok := props[name].(map[string]any)
			if !ok {
				missing = append(missing, name)
				continue
			}
			if name == "metadata" {
				continue
			}
			compare(t, where+"."+name, ft, ps)
		}
		for name := range props {
			topLevelMeta := where == "" && (name == "apiVersion" || name == "kind")
			if _, ok := goFields[name]; !ok && !topLevelMeta {
				extra = append(extra, name)
			}
		}
		sort.Strings(missing)
		sort.Strings(extra)
		if len(missing) > 0 {
			t.Errorf("%s: Go fields missing from the CRD schema: %v", where, missing)
		}
		if len(extra) > 0 {
			t.Errorf("%s: CRD properties with no Go field: %v", where, extra)
		}
	}
}

func TestCRDsMatchGoTypes(t *testing.T) {
	compare(t, "", reflect.TypeFor[v1.WritPolicy](), schemaOf(t, "../../deploy/k8s/crds/writ.dev_writpolicies.yaml"))
	compare(t, "", reflect.TypeFor[v1.MCPUpstream](), schemaOf(t, "../../deploy/k8s/crds/writ.dev_mcpupstreams.yaml"))
	compare(t, "", reflect.TypeFor[v1.AccessRequest](), schemaOf(t, "../../deploy/k8s/crds/writ.dev_accessrequests.yaml"))
}

func TestDeepCopyIsDeep(t *testing.T) {
	timeout := int32(30)
	p := &v1.WritPolicy{Spec: v1.WritPolicySpec{Upstreams: map[string]v1.UpstreamPolicy{
		"render": {Environments: map[string]string{"evm-1": "production"}, ProtectedEnvironments: []string{"production"}, ApprovalTimeoutSeconds: &timeout},
	}}}
	c := p.DeepCopy()
	u := c.Spec.Upstreams["render"]
	u.Environments["evm-1"] = "changed"
	u.ProtectedEnvironments[0] = "changed"
	*u.ApprovalTimeoutSeconds = 99
	orig := p.Spec.Upstreams["render"]
	if orig.Environments["evm-1"] != "production" || orig.ProtectedEnvironments[0] != "production" || *orig.ApprovalTimeoutSeconds != 30 {
		t.Fatalf("copy shares memory with the original: %+v", orig)
	}

	replicas := int32(2)
	up := &v1.MCPUpstream{Spec: v1.MCPUpstreamSpec{Replicas: &replicas, CredentialsSecretRef: &v1.SecretKeyRef{Name: "a", Key: "b"}}}
	uc := up.DeepCopy()
	*uc.Spec.Replicas = 5
	uc.Spec.CredentialsSecretRef.Name = "changed"
	if *up.Spec.Replicas != 2 || up.Spec.CredentialsSecretRef.Name != "a" {
		t.Fatal("MCPUpstream copy shares memory with the original")
	}
}

// The API server refuses a CRD with a field it doesn't know, e.g. from an
// unquoted comma in a one-line schema.
func TestCRDsDecodeStrictly(t *testing.T) {
	paths, err := filepath.Glob("../../deploy/k8s/crds/*.yaml")
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, path := range paths {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), "kind: CustomResourceDefinition") {
			continue
		}
		found++
		if err := yaml.UnmarshalStrict(b, &apiextensionsv1.CustomResourceDefinition{}); err != nil {
			t.Errorf("%s: %v", path, err)
		}
	}
	if found != 3 {
		t.Errorf("found %d CRDs, want 3", found)
	}
}

// The API server should refuse exactly the scopes that a gateway would refuse
// to put in a token. ("unknown" is left out: no policy lets it do anything.)
func TestGrantScopesMatchTokens(t *testing.T) {
	s := schemaOf(t, "../../deploy/k8s/crds/writ.dev_mcpupstreams.yaml")
	for _, k := range []string{"spec", "serviceAccountGrants", "", "scopes", ""} {
		if k == "" {
			s, _ = s["items"].(map[string]any)
			continue
		}
		props, _ := s["properties"].(map[string]any)
		s, _ = props[k].(map[string]any)
	}
	pattern, _ := s["pattern"].(string)
	if pattern == "" {
		t.Fatal("no pattern for scopes")
	}
	re := regexp.MustCompile(pattern)
	for _, scope := range []string{
		"*", "render:read", "render:*", "render:destructive@staging", "render/list_logs", "render/list_logs@evm-1", "a/b/c.d-e",
		"", "render", "render:", "render/", "render:admin", "*:read", "*@staging", "*/x", "render:read@", "render:read@a@b", "render/a b", "Render:read",
	} {
		_, err := identity.ParseScope(scope)
		if got := re.MatchString(scope); got != (err == nil) {
			t.Errorf("%q: the CRD says %v, the gateway %v", scope, got, err)
		}
	}
}
