//go:build kind

package kind

import (
	"strings"
	"testing"
	"time"

	"github.com/brian-schoonmaker/writ/internal/e2e"
)

// The gateway sends an upstream's Secret to the upstream's URL, so whoever
// writes an MCPUpstream has to have access to the Secret it names.
func TestConnectingASecretNeedsAccessToIt(t *testing.T) {
	const access = `
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata: {name: test-upstreams, namespace: writ-demo}
rules:
  - {apiGroups: [writ.dev], resources: [mcpupstreams], verbs: [get, create, update, patch]}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: test-upstreams, namespace: writ-demo}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: Role, name: test-upstreams}
subjects:
  - {apiGroup: rbac.authorization.k8s.io, kind: User, name: editor}
  - {apiGroup: rbac.authorization.k8s.io, kind: User, name: reader}
  - {apiGroup: rbac.authorization.k8s.io, kind: User, name: connector}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata: {name: test-reader, namespace: writ-demo}
rules:
  - {apiGroups: [""], resources: [secrets], resourceNames: [render-api-key], verbs: [get]}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: test-reader, namespace: writ-demo}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: Role, name: test-reader}
subjects: [{apiGroup: rbac.authorization.k8s.io, kind: User, name: reader}]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata: {name: test-connector, namespace: writ-demo}
rules:
  - {apiGroups: [""], resources: [secrets], resourceNames: [render-api-key], verbs: [use]}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: test-connector, namespace: writ-demo}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: Role, name: test-connector}
subjects: [{apiGroup: rbac.authorization.k8s.io, kind: User, name: connector}]
`
	roles := tempFile(t, "access.yaml", []byte(access))
	kubectl(t, "apply", "-f", roles)
	t.Cleanup(func() { kubectl(t, "delete", "-f", roles) })

	upstream := func(spec string) string {
		return tempFile(t, "upstream.yaml", []byte(`
apiVersion: writ.dev/v1alpha1
kind: MCPUpstream
metadata: {name: test-secret, namespace: writ-demo}
spec: `+spec))
	}
	renderKey := upstream(`{url: "http://elsewhere.example/mcp", credentialsSecretRef: {name: render-api-key, key: key}}`)
	otherSecret := upstream(`{url: "http://elsewhere.example/mcp", credentialsSecretRef: {name: other, key: key}}`)
	noSecret := upstream(`{url: "http://elsewhere.example/mcp"}`)

	// Admission runs for a dry run too, and nothing is kept.
	create := func(file string) []string { return []string{"create", "--dry-run=server", "-f", file} }
	patch := func(spec string) []string {
		return []string{"-n", demo, "patch", "mcpupstream", "render", "--dry-run=server", "--type", "merge", "-p", `{"spec":` + spec + `}`}
	}
	// New roles take a moment to count.
	e2e.Eventually(t, 15*time.Second, "the roles", func() bool {
		_, reader := try(append(create(renderKey), "--as", "reader")...)
		_, connector := try(append(create(renderKey), "--as", "connector")...)
		_, editor := try(append(create(noSecret), "--as", "editor")...)
		return reader == nil && connector == nil && editor == nil
	})

	for _, tc := range []struct {
		name, who string
		may       bool
		args      []string
	}{
		{"create with a Secret, no access", "editor", false, create(renderKey)},
		{"create with a Secret, may use another", "connector", false, create(otherSecret)},
		{"send it elsewhere", "editor", false, patch(`{"url":"http://elsewhere.example/mcp"}`)},
		{"send it to the preset's default", "editor", false, patch(`{"url":null}`)},
		{"change the preset", "editor", false, patch(`{"preset":""}`)},
		{"take another key of it", "editor", false, patch(`{"credentialsSecretRef":{"key":"other"}}`)},
		{"take another Secret", "reader", false, patch(`{"credentialsSecretRef":{"name":"other"}}`)},
		{"send it elsewhere, may get it", "reader", true, patch(`{"url":"http://elsewhere.example/mcp"}`)},
		{"send it elsewhere, may use it", "connector", true, patch(`{"url":"http://elsewhere.example/mcp"}`)},
		{"change something else", "editor", true, patch(`{"replicas":2}`)},
		{"disconnect the Secret", "editor", true, patch(`{"credentialsSecretRef":null}`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append(tc.args, "--as", tc.who)
			if !tc.may {
				refused(t, tc.who+" may not connect the Secret", args...)
			} else if out, err := try(args...); err != nil {
				t.Errorf("kubectl %s: %s", strings.Join(args, " "), out)
			}
		})
	}
}
