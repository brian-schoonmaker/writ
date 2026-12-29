//go:build kind

package kind

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/brian-schoonmaker/writ/internal/e2e"
)

const (
	gatewaySA = "system:serviceaccount:writ-demo:writ-gw-render"
	siteSA    = "system:serviceaccount:writ-system:writ-approvals"
)

// requestDeploy runs a Job whose agent asks to deploy production, and
// returns the AccessRequest its call waits on.
func requestDeploy(t *testing.T) string {
	t.Helper()
	kubectl(t, "-n", demo, "delete", "job", "deploy-prod", "--ignore-not-found", "--wait=true")
	kubectl(t, "apply", "-f", "deploy/k8s/demo/deploy-job.yaml")
	var name string
	e2e.Eventually(t, time.Minute, "a pending AccessRequest", func() bool {
		out, _ := try("-n", demo, "get", "accessrequests", "-o", `jsonpath={range .items[?(@.status.phase=="Pending")]}{.metadata.name}{"\n"}{end}`)
		name, _, _ = strings.Cut(out, "\n")
		return name != ""
	})
	return name
}

func request(t *testing.T, name, field string) string {
	t.Helper()
	return kubectl(t, "-n", demo, "get", "accessrequest", name, "-o", "jsonpath={"+field+"}")
}

// Two gateway replicas, one approvals site, and an API server that lets
// nobody else decide.
func TestApprovalsAcrossReplicas(t *testing.T) {
	restoreDemo(t)
	t.Cleanup(func() { kubectl(t, "-n", demo, "delete", "job", "deploy-prod", "--ignore-not-found") })
	kubectl(t, "patch", "writpolicy", "default", "--type", "merge", "-p", `{"spec":{"upstreams":{"render":{"protectedAction":"approve","approvalTimeoutSeconds":300}}}}`)
	kubectl(t, "-n", demo, "patch", "mcpupstream", "render", "--type", "merge", "-p", `{"spec":{"replicas":2}}`)
	settled(t, 2)
	time.Sleep(6 * time.Second) // gateways and the site poll the policy every few seconds

	// The addresses the site and the IdP are configured with.
	site := forward(t, "writ-system", "svc/writ-approvals", "8795", "8795")
	forward(t, demo, "svc/writ-idp", "8796", "8796")
	inbox := forward(t, demo, "svc/writ-inbox", "8797", "8797")
	messages := func() string { _, body := e2e.Get(t, e2e.NewClient(), inbox+"/messages"); return body }

	id := requestDeploy(t)
	link := site + "/r/" + id
	if got := request(t, id, ".spec.tool") + " " + request(t, id, ".spec.agent") + " " + request(t, id, ".spec.onBehalfOf"); got != "trigger_deploy deploy-agent@writ-demo alice@example.com" {
		t.Errorf("request: %s", got)
	}
	e2e.Contains(t, request(t, id, ".spec.args"), "srv-sim-prod-api")
	e2e.Eventually(t, 15*time.Second, "a message with the link", func() bool { return strings.Contains(messages(), link) })

	t.Run("the API server refuses everyone else", func(t *testing.T) {
		const approve = `{"status":{"phase":"Approved","approver":"admin"}}`
		patch := []string{"-n", demo, "patch", "accessrequest", id, "--type", "merge", "-p"}
		refused(t, "only the Writ approvals site can approve or deny", append(patch, approve, "--subresource=status")...)
		refused(t, "only the Writ approvals site can approve or deny", append(patch, approve, "--subresource=status", "--as", gatewaySA)...)
		refused(t, "an AccessRequest's request is immutable", append(patch, `{"spec":{"tool":"list_services"}}`)...)
		if phase := request(t, id, ".status.phase"); phase != "Pending" {
			t.Fatalf("phase: %s", phase)
		}
		refused(t, "only Writ gateways create AccessRequests", "create", "-f", forgedRequest(t, id))
	})

	mallory, bob := e2e.NewClient(), e2e.NewClient()
	_, page, _ := e2e.SignIn(t, mallory, link, "mallory@example.net")
	e2e.Contains(t, page, "mallory@example.net is not an approver")
	if code, _ := e2e.Decide(t, mallory, link, "approve", ""); code != 403 {
		t.Errorf("mallory's forged approval: %d", code)
	}
	alice := e2e.NewClient()
	_, page, _ = e2e.SignIn(t, alice, link, "alice@example.com")
	e2e.Contains(t, page, "two-person rule")
	if code, _ := e2e.Decide(t, alice, link, "approve", ""); code != 403 {
		t.Errorf("alice approves her own agent's deploy: %d", code)
	}
	e2e.SignIn(t, bob, link, "bob@example.com")
	if code, body := e2e.Decide(t, bob, link, "approve", "release v2"); code != 200 {
		t.Fatalf("bob approves: %d %s", code, body)
	}
	e2e.Contains(t, jobLog(t, "deploy-prod"), `\"status\":\"created\"`)
	if got := request(t, id, ".status.phase") + " " + request(t, id, ".status.approver") + " " + request(t, id, ".status.via"); got != "Approved bob@example.com sso" {
		t.Errorf("decision: %s", got)
	}
	e2e.Eventually(t, 15*time.Second, "the decision's message", func() bool { return strings.Contains(messages(), "*Approved* by bob@example.com") })
	refused(t, "an AccessRequest's decision is final", "-n", demo, "patch", "accessrequest", id, "--as", siteSA, "--subresource=status", "--type", "merge", "-p", `{"status":{"phase":"Denied"}}`)

	denied := requestDeploy(t)
	e2e.Decide(t, bob, site+"/r/"+denied, "deny", "change freeze")
	e2e.Contains(t, jobLog(t, "deploy-prod"), "denied by bob@example.com: change freeze")

	// A gateway that stops takes its waiting calls with it: nobody can
	// approve a call that nothing will forward.
	orphan := requestDeploy(t)
	kubectl(t, "-n", demo, "rollout", "restart", "deploy/writ-gw-render")
	e2e.Eventually(t, 2*time.Minute, "the orphan to be canceled", func() bool {
		out, _ := try("-n", demo, "get", "accessrequest", orphan, "-o", "jsonpath={.status.phase}")
		return out == "Canceled"
	})
	if _, page := e2e.Get(t, bob, site+"/r/"+orphan); strings.Contains(page, `value="approve"`) {
		t.Error("the site offers to approve a canceled call")
	}
	if _, page := e2e.Get(t, bob, site+"/"); !strings.Contains(page, id) {
		t.Error("the site no longer lists the earlier decision")
	}
}

// forgedRequest writes a copy of a real AccessRequest under a new name.
func forgedRequest(t *testing.T, id string) string {
	t.Helper()
	var ar map[string]any
	if err := json.Unmarshal([]byte(kubectl(t, "-n", demo, "get", "accessrequest", id, "-o", "json")), &ar); err != nil {
		t.Fatal(err)
	}
	ar["metadata"] = map[string]any{"name": "apr-forged", "namespace": demo}
	delete(ar, "status")
	b, err := json.Marshal(ar)
	if err != nil {
		t.Fatal(err)
	}
	return tempFile(t, "forged.json", b)
}
