package main

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brian-schoonmaker/writ/internal/e2e"
)

// The upstream's keys live for two seconds; one agent session outlives
// several without noticing.
func TestShortLivedCredentials(t *testing.T) {
	t.Parallel()
	sim, sts := simulateRender(t)
	g := serveGateway(t, []string{"WRIT_UPSTREAM_CLIENT_SECRET=" + stsSecret}, "-upstream-preset", "render", "-upstream-url", sim+"/mcp",
		"-upstream-oauth-token-url", sim+"/oauth/token", "-upstream-oauth-client-id", stsClient, "-no-policy")
	agent := e2e.Connect(t, g.mcp, "")

	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		agent.MustCall(t, "list_services", "")
	}
	if n := strings.Count(g.log.String(), "upstream credential refreshed"); n < 3 {
		t.Errorf("%d credentials in 5s, want at least 3", n)
	}
	if strings.Contains(g.log.String(), "rejected") {
		t.Error("a key was used past its expiry")
	}

	// An incident: every key is revoked before it expires.
	req, _ := http.NewRequest(http.MethodPost, sim+"/oauth/revoke", nil)
	req.SetBasicAuth(sts.ClientID, sts.ClientSecret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	agent.MustCall(t, "list_services", "")

	status := g.adminGet(t, "/credentials")
	e2e.Contains(t, status, `"source":"oauth `+sim+`/oauth/token"`, `"fingerprint"`)
	if strings.Contains(status+g.log.String(), "rnd_sts_") {
		t.Error("the credential itself is shown or logged")
	}
}

// Something else (Vault Agent, a Kubernetes Secret volume) replaces the
// credential file.
func TestCredentialFile(t *testing.T) {
	t.Parallel()
	sim, _ := simulateRender(t)
	path := filepath.Join(t.TempDir(), "key")
	writeFile(t, path, simKey+"\n")
	g := serveGateway(t, nil, "-upstream-preset", "render", "-upstream-url", sim+"/mcp", "-upstream-token-file", path, "-no-policy")
	agent := e2e.Connect(t, g.mcp, "")
	agent.MustCall(t, "list_services", "")

	replace := func(key string) {
		writeFile(t, path+".new", key)
		if err := os.Rename(path+".new", path); err != nil {
			t.Fatal(err)
		}
	}
	replace("rnd_expired_key")
	agent.MustFail(t, "list_services", "", "rejected")
	if !e2e.Up(g.base + "/healthz") {
		t.Error("a bad credential took the gateway down")
	}
	replace(simKey)
	e2e.Eventually(t, 10*time.Second, "the new key to be used", func() bool { return !agent.Call("list_services", "").IsError })
	e2e.Contains(t, g.log.String(), "upstream credential rotated")
}
