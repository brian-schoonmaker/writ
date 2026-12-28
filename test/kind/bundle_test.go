//go:build kind

package kind

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/brian-schoonmaker/writ/internal/e2e"
)

const trusted = `jsonpath={.data.ca\.crt}`

// Replacing the controller's key, the way docs/operations.md says to. A
// gateway that still trusts the old certificate gets no policy.
func TestReplacingTheControllersKey(t *testing.T) {
	settled(t, 1)
	inGateway := func() string { return kubectl(t, "-n", demo, "get", "cm", "writ-gw-render", "-o", trusted) }
	old := inGateway()
	if !strings.Contains(old, "BEGIN CERTIFICATE") || strings.Contains(old, "PRIVATE KEY") {
		t.Fatalf("the gateway trusts: %q", old)
	}

	// An upgrade applies the empty Secret again.
	key := func() string {
		return kubectl(t, "-n", "writ-system", "get", "secret", "writ-controller-tls", "-o", "jsonpath={.data}")
	}
	before := key()
	kubectl(t, "apply", "-k", "deploy/k8s")
	if before == "" || key() != before {
		t.Error("applying the manifests again changed the controller's key")
	}

	kubectl(t, "-n", "writ-system", "patch", "secret", "writ-controller-tls", "--type", "merge", "-p", `{"data":null}`)
	kubectl(t, "-n", "writ-system", "rollout", "restart", "deploy/writ-controller")
	kubectl(t, "-n", "writ-system", "rollout", "status", "deploy/writ-controller", "--timeout=100s")
	e2e.Eventually(t, time.Minute, "the gateway to be given the new certificate", func() bool { return inGateway() != old })
	if site := kubectl(t, "-n", "writ-system", "get", "cm", "writ-controller-ca", "-o", trusted); site != inGateway() {
		t.Error("the approvals site and the gateways are given different certificates")
	}
	settled(t, 1)
	kubectl(t, "-n", "writ-system", "rollout", "restart", "deploy/writ-approvals")
	kubectl(t, "-n", "writ-system", "rollout", "status", "deploy/writ-approvals", "--timeout=100s")

	// To a gateway with the old certificate, the controller is now an impostor.
	config, err := json.Marshal(map[string]any{
		"apiVersion": "v1", "kind": "ConfigMap",
		"metadata": map[string]string{"name": "test-old-trust", "namespace": demo},
		"data":     map[string]string{"opa.yaml": kubectl(t, "-n", demo, "get", "cm", "writ-gw-render", "-o", `jsonpath={.data.opa\.yaml}`), "ca.crt": old},
	})
	if err != nil {
		t.Fatal(err)
	}
	files := []string{"-f", tempFile(t, "config.json", config), "-f", tempFile(t, "pod.yaml", []byte(`
apiVersion: v1
kind: Pod
metadata: {name: test-old-trust, namespace: writ-demo}
spec:
  restartPolicy: Never
  securityContext: {runAsNonRoot: true, seccompProfile: {type: RuntimeDefault}}
  containers:
    - name: gateway
      image: writ:dev
      imagePullPolicy: IfNotPresent
      command: [writ, serve, -upstream-name=render, "-upstream-url=http://rendersim.writ-demo.svc:8091/mcp", -policy-config=/etc/writ/opa.yaml, -ready-timeout=10s]
      volumeMounts: [{name: config, mountPath: /etc/writ, readOnly: true}]
      securityContext: {allowPrivilegeEscalation: false, readOnlyRootFilesystem: true, capabilities: {drop: [ALL]}}
  volumes: [{name: config, configMap: {name: test-old-trust}}]
`))}
	kubectl(t, append([]string{"apply"}, files...)...)
	t.Cleanup(func() { kubectl(t, append([]string{"delete", "--wait=false"}, files...)...) })
	e2e.Eventually(t, time.Minute, "a gateway with the old certificate to give up", func() bool {
		return kubectl(t, "-n", demo, "get", "pod", "test-old-trust", "-o", "jsonpath={.status.phase}") == "Failed"
	})
	if log := kubectl(t, "-n", demo, "logs", "test-old-trust"); !strings.Contains(log, "certificate signed by unknown authority") {
		t.Errorf("it doesn't say why:\n%s", log)
	}
}
