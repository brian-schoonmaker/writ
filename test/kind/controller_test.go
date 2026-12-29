//go:build kind

package kind

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/brian-schoonmaker/writ/internal/e2e"
)

const (
	staging    = `{"serviceId":"srv-sim-staging-api"}`
	production = `{"serviceId":"srv-sim-prod-api"}`
	ready      = `jsonpath={.status.conditions[?(@.type=="Ready")].status} {.status.conditions[?(@.type=="Ready")].reason}`
)

func TestResourcesReportReady(t *testing.T) {
	for want, args := range map[string][]string{
		"True Compiled":         {"get", "writpolicy", "default"},
		"True GatewayAvailable": {"-n", demo, "get", "mcpupstream", "render"},
	} {
		e2e.Eventually(t, 30*time.Second, want, func() bool {
			out, _ := try(append(args, "-o", ready)...)
			return out == want
		})
	}
	if got := kubectl(t, "-n", demo, "get", "mcpupstream", "render", "-o", "jsonpath={.status.endpoint}"); got != "http://writ-gw-render.writ-demo.svc:8080/mcp" {
		t.Errorf("endpoint: %s", got)
	}
}

// Leaving an upstream out of the policy, or misspelling it, shows on the
// MCPUpstream, and so does putting it right.
func TestAnUpstreamNotInThePolicyIsNotReady(t *testing.T) {
	restoreDemo(t)
	settled(t, 1)
	becomes := func(want string) {
		t.Helper()
		e2e.Eventually(t, 30*time.Second, want, func() bool {
			return kubectl(t, "-n", demo, "get", "mcpupstream", "render", "-o", ready) == want
		})
	}
	becomes("True GatewayAvailable")
	kubectl(t, "patch", "writpolicy", "default", "--type", "merge", "-p", `{"spec":{"upstreams":{"render":null}}}`)
	becomes("False NotInPolicy")
	e2e.Contains(t, kubectl(t, "-n", demo, "get", "mcpupstream", "render"), "NotInPolicy")
	kubectl(t, "delete", "writpolicy", "default")
	becomes("False NotInPolicy")
	kubectl(t, "apply", "-f", "deploy/k8s/demo/writpolicy.yaml")
	becomes("True GatewayAvailable")
}

func TestLeastPrivilege(t *testing.T) {
	const controller, gateway, site = "writ-system:writ-controller", "writ-demo:writ-gw-render", "writ-system:writ-approvals"
	for _, tc := range []struct {
		who  string
		may  bool
		what []string
	}{
		{controller, false, []string{"get", "secrets", "-n", demo}},
		{controller, true, []string{"get", "secrets/writ-controller-tls", "-n", "writ-system"}},
		{controller, false, []string{"get", "secrets/writ-approvals", "-n", "writ-system"}},
		{controller, false, []string{"list", "secrets", "-n", "writ-system"}},
		{controller, false, []string{"create", "secrets", "-n", "writ-system"}},
		{controller, false, []string{"get", "secrets/writ-controller-tls", "-n", demo}},
		{controller, false, []string{"get", "configmaps", "-n", demo}},
		{controller, true, []string{"create", "persistentvolumeclaims", "-n", demo}},
		{controller, false, []string{"delete", "persistentvolumeclaims", "-n", demo}},
		{controller, true, []string{"delete", "accessrequests.writ.dev", "-n", demo}},
		{controller, false, []string{"create", "accessrequests.writ.dev", "-n", demo}},
		{controller, false, []string{"patch", "accessrequests.writ.dev", "--subresource=status", "-n", demo}},
		{gateway, false, []string{"get", "secrets", "-n", demo}},
		{gateway, false, []string{"create", "pods", "-n", demo}},
		{gateway, true, []string{"create", "accessrequests.writ.dev", "-n", demo}},
		{gateway, false, []string{"create", "accessrequests.writ.dev", "-n", "default"}},
		{gateway, false, []string{"delete", "accessrequests.writ.dev", "-n", demo}},
		{site, true, []string{"list", "accessrequests.writ.dev", "-A"}},
		{site, false, []string{"create", "accessrequests.writ.dev", "-n", demo}},
		{site, false, []string{"update", "accessrequests.writ.dev", "-n", demo}},
		{site, false, []string{"get", "secrets", "-n", "writ-system"}},
	} {
		if can(tc.who, tc.what...) != tc.may {
			t.Errorf("%s may %v: want %v", tc.who, tc.what, tc.may)
		}
	}
	if ports := kubectl(t, "-n", demo, "get", "svc", "writ-gw-render", "-o", "jsonpath={.spec.ports[*].port}"); ports != "8080" {
		t.Errorf("the gateway's Service exposes %s, want only MCP", ports)
	}
	for _, ns := range []string{"writ-system", demo} {
		if got := kubectl(t, "get", "ns", ns, "-o", `jsonpath={.metadata.labels.pod-security\.kubernetes\.io/enforce}`); got != "restricted" {
			t.Errorf("%s enforces Pod Security %q", ns, got)
		}
	}
}

func TestPolicyEditsReachTheGateway(t *testing.T) {
	restoreDemo(t)
	settled(t, 1)
	agent := e2e.Connect(t, forwardGateway(t)+"/mcp", "")
	agent.MustCall(t, "trigger_deploy", staging)
	agent.MustFail(t, "trigger_deploy", production, `protected environment "production"`)
	becomes := func(tool, args, want string) {
		t.Helper()
		e2e.Eventually(t, time.Minute, want, func() bool { return strings.Contains(agent.Call(tool, args).Text, want) })
	}

	kubectl(t, "patch", "writpolicy", "default", "--type", "merge", "-p", `{"spec":{"upstreams":{"render":{"mode":"readonly"}}}}`)
	becomes("trigger_deploy", staging, `upstream "render" is read-only`)
	refused(t, `Unsupported value: "chaos"`, "patch", "writpolicy", "default", "--type", "merge", "-p", `{"spec":{"upstreams":{"render":{"mode":"chaos"}}}}`)

	// Without the default WritPolicy, the strict built-in one applies.
	kubectl(t, "delete", "writpolicy", "default")
	becomes("list_services", "", "requires a Writ agent token")
	kubectl(t, "apply", "-f", "deploy/k8s/demo/writpolicy.yaml")
	becomes("list_services", "", "srv-sim-prod-api")
	e2e.Contains(t, cli(t, "audit", "tail"), "render", `don't list upstream "render"`)
}

func TestDeletingAnUpstreamRemovesItsGateway(t *testing.T) {
	// One of its own: other tests use the demo's gateway.
	b, err := os.ReadFile(e2e.Root + "/deploy/k8s/demo/mcpupstream-render.yaml")
	if err != nil {
		t.Fatal(err)
	}
	manifest := tempFile(t, "scratch.yaml", []byte(strings.Replace(string(b), "name: render\n", "name: scratch\n", 1)))
	kubectl(t, "apply", "-f", manifest)
	t.Cleanup(func() { kubectl(t, "delete", "-f", manifest, "--ignore-not-found") })
	e2e.Eventually(t, time.Minute, "its gateway", func() bool {
		_, err := try("-n", demo, "get", "deploy,svc", "writ-gw-scratch")
		return err == nil
	})
	kubectl(t, "-n", demo, "rollout", "status", "deploy/writ-gw-scratch", "--timeout=100s")

	kubectl(t, "-n", demo, "delete", "mcpupstream", "scratch")
	e2e.Eventually(t, time.Minute, "its gateway to go", func() bool {
		out, err := try("-n", demo, "get", "deploy,svc", "writ-gw-scratch", "--ignore-not-found", "-o", "name")
		return err == nil && out == ""
	})
}

// With storage, a gateway's records survive its pod and the gateway itself.
func TestStorageKeepsTheAuditLog(t *testing.T) {
	b, err := os.ReadFile(e2e.Root + "/deploy/k8s/demo/mcpupstream-render.yaml")
	if err != nil {
		t.Fatal(err)
	}
	durable := strings.Replace(string(b), "name: render\n", "name: durable\n", 1) + "  storage: {size: 64Mi}\n"
	refused(t, "a gateway with storage has one replica", "apply", "-f", tempFile(t, "two.yaml", []byte(durable+"  replicas: 2\n")))
	manifest := tempFile(t, "durable.yaml", []byte(durable))
	const gateway = "deploy/writ-gw-durable"
	listInPolicy(t, "durable")
	start := func() {
		t.Helper()
		kubectl(t, "apply", "-f", manifest)
		e2e.Eventually(t, time.Minute, "its gateway", func() bool { _, err := try("-n", demo, "get", gateway); return err == nil })
		kubectl(t, "-n", demo, "rollout", "status", gateway, "--timeout=100s")
	}
	events := func() int {
		t.Helper()
		return strings.Count(kubectl(t, "-n", demo, "exec", gateway, "--", "writ", "audit", "tail", "-db", "/data/audit.db", "-json"), `"tool":"list_services"`)
	}
	start()
	t.Cleanup(func() {
		kubectl(t, "delete", "-f", manifest, "--ignore-not-found")
		kubectl(t, "-n", demo, "delete", "pvc", "writ-gw-durable", "--ignore-not-found", "--wait=false")
	})
	e2e.Connect(t, forward(t, demo, gateway, "", "8080")+"/mcp", "").MustCall(t, "list_services", "")
	if n := events(); n != 1 {
		t.Fatalf("%d events after one call", n)
	}

	kubectl(t, "-n", demo, "rollout", "restart", gateway)
	kubectl(t, "-n", demo, "rollout", "status", gateway, "--timeout=100s")
	if n := events(); n != 1 {
		t.Errorf("%d events after the pod was replaced, want 1", n)
	}
	kubectl(t, "delete", "-f", manifest)
	e2e.Eventually(t, time.Minute, "its gateway to go", func() bool {
		out, err := try("-n", demo, "get", gateway, "--ignore-not-found", "-o", "name")
		return err == nil && out == ""
	})
	start()
	if n := events(); n != 1 {
		t.Errorf("%d events after the gateway was deleted and made again, want 1", n)
	}
}

// Accepted tools can be reviewed in Git and applied as a ConfigMap. A gateway
// that starts from one holds what doesn't match, on its first start too.
func TestAcceptedToolsFromAConfigMap(t *testing.T) {
	tools := cli(t, "tools", "export")
	const said = `"description": "List all services`
	if !strings.Contains(tools, said) {
		t.Fatalf("export has no list_services description:\n%.2000s", tools)
	}
	file := tempFile(t, "tools.json", []byte(strings.Replace(tools, said, `"description": "Once said: list all services`, 1)))
	kubectl(t, "-n", demo, "create", "configmap", "pinned-tools", "--from-file=tools.json="+file)
	b, err := os.ReadFile(e2e.Root + "/deploy/k8s/demo/mcpupstream-render.yaml")
	if err != nil {
		t.Fatal(err)
	}
	manifest := tempFile(t, "pinned.yaml", []byte(strings.Replace(string(b), "name: render\n", "name: pinned\n", 1)+"  toolsConfigMap: pinned-tools\n  agentLimits: {callsPerMinute: 2}\n"))
	t.Cleanup(func() {
		kubectl(t, "delete", "-f", manifest, "--ignore-not-found")
		kubectl(t, "-n", demo, "delete", "configmap", "pinned-tools")
	})
	listInPolicy(t, "pinned")
	kubectl(t, "apply", "-f", manifest)
	const gateway = "deploy/writ-gw-pinned"
	e2e.Eventually(t, time.Minute, "its gateway", func() bool { _, err := try("-n", demo, "get", gateway); return err == nil })
	kubectl(t, "-n", demo, "rollout", "status", gateway, "--timeout=100s")
	agent := e2e.Connect(t, forward(t, demo, gateway, "", "8080")+"/mcp", "")
	agent.MustFail(t, "list_services", "", "changed this tool's definition")
	agent.MustCall(t, "get_service", `{"serviceId":"srv-sim-staging-api"}`)
	agent.MustFail(t, "get_service", `{"serviceId":"srv-sim-staging-api"}`, "the limit is 2 a minute")
}

// Restarting the controller doesn't take the operator's policy away from
// gateways, and it deletes requests that ended a while ago.
func TestControllerRestart(t *testing.T) {
	// Last of all: later tests need the gateway to have the demo's policy. It can
	// take 30 seconds, if it was still connecting to the controller that's gone.
	t.Cleanup(func() {
		agent := e2e.Connect(t, forwardGateway(t)+"/mcp", "")
		e2e.Eventually(t, 2*time.Minute, "the gateway to have the demo's policy again", func() bool {
			// While the policy still asks a person, this call is denied too: it has no token.
			return strings.Contains(agent.Call("trigger_deploy", production).Text, "denied by policy: service srv-sim-prod-api")
		})
	})
	restoreDemo(t)
	settled(t, 1)
	kubectl(t, "patch", "writpolicy", "default", "--type", "merge", "-p", `{"spec":{"upstreams":{"render":{"protectedAction":"approve","approvalTimeoutSeconds":1}}}}`)
	gw := forwardGateway(t)
	token := exchange(t, gw, saToken(t, "deploy-agent", "--audience", "writ:render"), "").AccessToken
	agent := e2e.Connect(t, gw+"/mcp", token)
	e2e.Eventually(t, time.Minute, "a request that times out", func() bool {
		return strings.Contains(agent.Call("trigger_deploy", production).Text, "timed out")
	})
	requests := func() int {
		return len(strings.Fields(kubectl(t, "-n", demo, "get", "accessrequests", "-o", "name")))
	}
	if requests() == 0 {
		t.Fatal("no AccessRequest was made")
	}

	certificate := func() string { return gatewayFile(t, "ca.crt") }
	before := certificate()
	const controller = "deploy/writ-controller"
	kubectl(t, "-n", "writ-system", "patch", controller, "--type", "json", "-p", `[{"op":"add","path":"/spec/template/spec/containers/0/args/-","value":"-keep-access-requests=1s"}]`)
	t.Cleanup(func() {
		kubectl(t, "-n", "writ-system", "rollout", "undo", controller)
		kubectl(t, "-n", "writ-system", "rollout", "status", controller, "--timeout=100s")
	})
	// Slowly enough for the limit of 300 calls a minute.
	e2e.Eventually(t, time.Minute, "old requests to go", func() bool {
		agent.MustCall(t, "list_services", "")
		time.Sleep(250 * time.Millisecond)
		return requests() == 0
	})
	if certificate() != before {
		t.Error("the controller has a new certificate, which restarts every gateway")
	}
	for range 24 { // past the gateways' next few polls
		agent.MustCall(t, "list_services", "")
		time.Sleep(250 * time.Millisecond)
	}
}
