//go:build kind

// Package kind tests Writ on Kubernetes: the controller, token exchange for
// workloads, and approvals stored as AccessRequests. What the reconcilers
// and handlers decide is tested in internal/; these tests cover what needs a
// real API server, kubelet, and pods.
//
//	make test-kind
//
// It creates a cluster of its own ("writ-test") and deletes it.
// KEEP_RUNNING=1 leaves it up.
package kind

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/brian-schoonmaker/writ/internal/e2e"
)

const demo = "writ-demo"

var kubeconfig string

func TestMain(m *testing.M) { os.Exit(run(m)) }

func run(m *testing.M) int {
	dir, err := os.MkdirTemp("", "writ-kind")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	kubeconfig = filepath.Join(dir, "kubeconfig")
	vars := []string{"KIND_CLUSTER=writ-test", "KUBECONFIG_WRIT=" + kubeconfig}
	if os.Getenv("KEEP_RUNNING") == "" {
		defer func() {
			_, _ = e2e.Run(nil, "make", append([]string{"kind-down"}, vars...)...)
			_ = os.RemoveAll(dir)
		}()
	} else {
		fmt.Fprintln(os.Stderr, "the cluster stays up; use: kubectl --kubeconfig", kubeconfig)
	}
	if _, err := e2e.Run(nil, "make", append([]string{"kind-up"}, vars...)...); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	code := m.Run()
	if code != 0 {
		for _, d := range [][2]string{{"writ-system", "writ-controller"}, {"writ-system", "writ-approvals"}, {demo, "writ-gw-render"}} {
			logs, _ := try("-n", d[0], "logs", "deploy/"+d[1], "--tail=50")
			fmt.Fprintf(os.Stderr, "--- %s\n%s\n", d[1], logs)
		}
	}
	return code
}

// try runs kubectl and returns its output, trimmed.
func try(args ...string) (string, error) {
	out, err := e2e.Run(nil, "kubectl", append([]string{"--kubeconfig", kubeconfig}, args...)...)
	return strings.TrimSpace(out), err
}

func kubectl(t *testing.T, args ...string) string {
	t.Helper()
	out, err := try(args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// refused is kubectl for a command the API server has to refuse, saying why.
func refused(t *testing.T, why string, args ...string) {
	t.Helper()
	if out, err := try(args...); err == nil || !strings.Contains(out, why) {
		t.Errorf("kubectl %s\ngot: %s\nwant a refusal with: %s", strings.Join(args, " "), out, why)
	}
}

// can reports what `kubectl auth can-i` says for a ServiceAccount.
func can(serviceAccount string, args ...string) bool {
	out, _ := try(append([]string{"auth", "can-i", "--as", "system:serviceaccount:" + serviceAccount}, args...)...)
	return strings.HasPrefix(out, "yes") || strings.HasSuffix(out, "\nyes")
}

// restoreDemo puts the demo's policy and gateway back after a test. It
// replaces them: apply would keep fields the test added with patch.
func restoreDemo(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		kubectl(t, "replace", "-f", "deploy/k8s/demo/writpolicy.yaml", "-f", "deploy/k8s/demo/mcpupstream-render.yaml")
		settled(t, 1)
	})
}

// listInPolicy lets agents use an upstream of the test's own, which policy
// denies otherwise, and waits until the controller serves that.
func listInPolicy(t *testing.T, name string) {
	t.Helper()
	patch := func(settings string) {
		kubectl(t, "patch", "writpolicy", "default", "--type", "merge", "-p", `{"spec":{"upstreams":{"`+name+`":`+settings+`}}}`)
	}
	patch(`{"mode":"readwrite"}`)
	t.Cleanup(func() { patch("null") })
	e2e.Eventually(t, time.Minute, "the policy to list "+name, func() bool {
		generations := strings.Fields(kubectl(t, "get", "writpolicy", "default", "-o", "jsonpath={.metadata.generation} {.status.observedGeneration}"))
		return len(generations) == 2 && generations[0] == generations[1]
	})
}

// settled waits until the Render gateway has exactly n pods, all ready. MCP
// sessions live in one pod, so tests don't start during a rollout.
func settled(t *testing.T, n int) {
	t.Helper()
	e2e.Eventually(t, 2*time.Minute, fmt.Sprintf("%d ready gateway pod(s)", n), func() bool {
		if _, err := try("-n", demo, "rollout", "status", "deploy/writ-gw-render", "--timeout=100s"); err != nil {
			return false
		}
		out, err := try("-n", demo, "get", "pods", "-l", "app.kubernetes.io/instance=render", "-o", `jsonpath={range .items[*]}{.status.conditions[?(@.type=="Ready")].status} {end}`)
		return err == nil && out == strings.TrimSpace(strings.Repeat("True ", n))
	})
}

// forward port-forwards to a target and returns the local base URL. local
// may be "" for any free port.
func forward(t *testing.T, namespace, target, local, remote string) string {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	c := exec.CommandContext(ctx, "kubectl", "--kubeconfig", kubeconfig, "-n", namespace, "port-forward", target, local+":"+remote)
	out, err := c.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	c.Stderr = os.Stderr
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); _ = c.Wait() })
	line, err := bufio.NewReader(out).ReadString('\n') // "Forwarding from 127.0.0.1:NNNN -> 8080"
	m := regexp.MustCompile(`127\.0\.0\.1:(\d+)`).FindStringSubmatch(line)
	if m == nil {
		t.Fatalf("port-forward %s: %q %v", target, line, err)
	}
	return "http://localhost:" + m[1]
}

func forwardGateway(t *testing.T) string {
	t.Helper()
	return forward(t, demo, "deploy/writ-gw-render", "", "8080")
}

// gatewayFile is a file of the Render gateway's configuration, as its next pods
// see it.
func gatewayFile(t *testing.T, name string) string {
	t.Helper()
	return kubectl(t, "-n", demo, "get", "deploy", "writ-gw-render", "-o", `jsonpath={.spec.template.metadata.annotations.writ\.dev/`+strings.ReplaceAll(name, ".", `\.`)+`}`)
}

// cli runs writ against the gateway's admin API, which only its pod can
// reach; the token comes from the pod too.
func cli(t *testing.T, args ...string) string {
	t.Helper()
	admin := forward(t, demo, "deploy/writ-gw-render", "", "9090")
	token := kubectl(t, "-n", demo, "exec", "deploy/writ-gw-render", "--", "writ", "admin-token", "-file", "/data/admin-token")
	return e2e.MustRun(t, []string{"WRIT_ADMIN_TOKEN=" + token}, "go", append(append([]string{"run", "./cmd/writ"}, args...), "-url", admin)...)
}

// jobLog waits for an agent's Job to end, either way, and returns its output.
func jobLog(t *testing.T, job string) string {
	t.Helper()
	e2e.Eventually(t, 90*time.Second, job+" to finish", func() bool {
		out, _ := try("-n", demo, "get", "job", job, "-o", "jsonpath={.status.succeeded}{.status.failed}")
		return out != ""
	})
	return kubectl(t, "-n", demo, "logs", "job/"+job)
}

func tempFile(t *testing.T, name string, content []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
