//go:build kind

package kind

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/brian-schoonmaker/writ/internal/e2e"
)

type exchanged struct {
	AccessToken string `json:"access_token"`
	Scope       string `json:"scope"`
	ExpiresIn   int    `json:"expires_in"`
	Error       string `json:"error"`
}

// exchange trades a ServiceAccount token for a Writ token (RFC 8693).
func exchange(t *testing.T, gateway, subject, scope string) exchanged {
	t.Helper()
	form := url.Values{
		"grant_type":         {"urn:ietf:params:oauth:grant-type:token-exchange"},
		"subject_token":      {subject},
		"subject_token_type": {"urn:ietf:params:oauth:token-type:jwt"},
	}
	if scope != "" {
		form.Set("scope", scope)
	}
	resp, err := http.PostForm(gateway+"/token", form)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out exchanged
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func saToken(t *testing.T, serviceAccount string, args ...string) string {
	t.Helper()
	return kubectl(t, append([]string{"-n", demo, "create", "token", serviceAccount}, args...)...)
}

// A pod with no Secret and no API-server token gets work done.
func TestSecretlessAgentPod(t *testing.T) {
	settled(t, 1)
	kubectl(t, "-n", demo, "delete", "job", "readonly-agent", "--ignore-not-found")
	kubectl(t, "apply", "-f", "deploy/k8s/demo/agent-job.yaml")
	t.Cleanup(func() { kubectl(t, "-n", demo, "delete", "job", "readonly-agent", "--ignore-not-found") })
	e2e.Contains(t, jobLog(t, "readonly-agent"), `for a Writ token (scope "render:read"`, "srv-sim-prod-api")
	pod := kubectl(t, "-n", demo, "get", "pod", "-l", "job-name=readonly-agent", "-o", "jsonpath={.items[0].metadata.name}")
	e2e.Contains(t, cli(t, "token", "list"), "readonly-agent", "pod "+demo+"/"+pod)
}

func TestTokenExchange(t *testing.T) {
	restoreDemo(t)
	settled(t, 1)
	gw := forwardGateway(t)
	deployer := saToken(t, "deploy-agent", "--audience", "writ:render", "--duration", "10m")
	reader := saToken(t, "readonly-agent", "--audience", "writ:render")

	got := exchange(t, gw, deployer, "")
	if got.Scope != "render:destructive" || got.ExpiresIn > 600 || got.ExpiresIn < 500 {
		t.Errorf("exchange: scope %q, expires in %ds (the subject token has 600s)", got.Scope, got.ExpiresIn)
	}
	agent := e2e.Connect(t, gw+"/mcp", got.AccessToken)
	agent.MustCall(t, "trigger_deploy", staging)
	agent.MustFail(t, "trigger_deploy", production, `protected environment "production"`)
	if narrow := exchange(t, gw, deployer, "render:read"); narrow.Scope != "render:read" {
		t.Errorf("narrowed scope: %+v", narrow)
	}

	for name, tc := range map[string]struct{ subject, scope, want string }{
		"a token for the API server":   {saToken(t, "default"), "", "invalid_grant"},
		"a token for another gateway":  {saToken(t, "deploy-agent", "--audience", "writ:files"), "", "invalid_grant"},
		"a workload without a grant":   {saToken(t, "default", "--audience", "writ:render"), "", "unauthorized_client"},
		"a scope beyond the grant":     {reader, "render:destructive", "invalid_scope"},
		"something that isn't a token": {"not-a-jwt", "", "invalid_grant"},
	} {
		if got := exchange(t, gw, tc.subject, tc.scope); got.Error != tc.want || got.AccessToken != "" {
			t.Errorf("%s: error %q, want %q", name, got.Error, tc.want)
		}
	}

	// Taking a grant away with kubectl ends the exchange, and one can be for
	// single tools in one environment.
	kubectl(t, "-n", demo, "patch", "mcpupstream", "render", "--type", "json", "-p", `[
		{"op":"remove","path":"/spec/serviceAccountGrants/1"},
		{"op":"replace","path":"/spec/serviceAccountGrants/0/scopes","value":["render/list_services","render/trigger_deploy@staging"]}]`)
	e2e.Eventually(t, time.Minute, "the grants to change", func() bool {
		var grants []any
		return json.Unmarshal([]byte(gatewayFile(t, "grants.json")), &grants) == nil && len(grants) == 1
	})
	settled(t, 1)
	gw = forwardGateway(t)
	if got := exchange(t, gw, reader, ""); got.Error != "unauthorized_client" {
		t.Errorf("readonly-agent after its grant was removed: %+v", got)
	}
	got = exchange(t, gw, deployer, "")
	if got.Scope != "render/list_services render/trigger_deploy@staging" {
		t.Fatalf("deploy-agent, whose grant was narrowed: %+v", got)
	}
	agent = e2e.Connect(t, gw+"/mcp", got.AccessToken)
	agent.MustCall(t, "list_services", "{}")
	agent.MustCall(t, "trigger_deploy", staging)
	agent.MustFail(t, "trigger_deploy", production, "it's only for staging")
	agent.MustFail(t, "list_deploys", staging, "doesn't allow the tool list_deploys")
}
