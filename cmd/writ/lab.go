package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/brian-schoonmaker/writ/internal/gateway"
	"github.com/brian-schoonmaker/writ/internal/lab"
	"github.com/brian-schoonmaker/writ/internal/labapi"
	"github.com/brian-schoonmaker/writ/internal/labui"
	"github.com/brian-schoonmaker/writ/internal/oidc"
	"github.com/brian-schoonmaker/writ/internal/policy"
	"github.com/brian-schoonmaker/writ/policies"
)

const labUsage = `usage: writ lab [flags]

Serve the scenario lab: the web console at /, and an API (/api/v1,
described at /api/v1/openapi.yaml) to create, validate, and run setups and
scenarios in sandboxed gateways. The files live in -dir.

On your machine (the default) it serves loopback only, without sign-in:

  writ lab                          # http://localhost:8799, workspace ./scenarios
  writ lab -dir ~/my-scenarios      # another workspace

Deployed for a team, people sign in with OIDC and the lab policy
(data.writ.lab.decision; lists in data.writ.lab_access) decides who may view,
edit, run, and decide:

  WRIT_LAB_OIDC_CLIENT_SECRET=… writ lab -listen :8799 \
    -public-url https://lab.example.com -oidc-issuer https://accounts.example.com \
    -oidc-client-id writ-lab -policy-config /etc/writ/opa.yaml -dir /data/scenarios

`

func labCmd(args []string) error {
	fs := flag.NewFlagSet("lab", flag.ExitOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, labUsage); fs.PrintDefaults() }
	listen := fs.String("listen", "127.0.0.1:8799", "address to serve on (beyond loopback only with -oidc-issuer)")
	dir := fs.String("dir", "scenarios", "workspace: scenario files, with setups in setups/")
	publicURL := fs.String("public-url", "", "the lab's URL as people reach it (needed with -oidc-issuer); the OIDC redirect is <public-url>/auth/callback")
	oidcIssuer := fs.String("oidc-issuer", "", "require sign-in with this OpenID Connect issuer (Google, Okta, Entra ID, Dex, writ-dev idp)")
	oidcClientID := fs.String("oidc-client-id", "writ-lab", "OAuth client ID registered with the issuer")
	oidcSecretEnv := fs.String("oidc-client-secret-env", "WRIT_LAB_OIDC_CLIENT_SECRET", "environment variable holding the OAuth client secret")
	oidcBackchannel := fs.String("oidc-backchannel", "", "reach the issuer at this base URL for server-to-server calls when it differs from what browsers use (e.g. http://idp:8796 in Docker)")
	policyConfig := fs.String("policy-config", "", "OPA configuration naming the policy bundle that decides who may use the lab (default: Writ's built-in policy and settings)")
	sessionKeyEnv := fs.String("session-key-env", "", "environment variable holding a base64 key (32+ bytes) for session cookies, so sessions survive restarts (default: a new key each start)")
	_ = fs.Parse(args)

	host, _, err := net.SplitHostPort(*listen)
	if err != nil {
		return fmt.Errorf("-listen: %w", err)
	}
	loopback := host == "localhost"
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		loopback = true
	}
	if !loopback && *oidcIssuer == "" {
		return errors.New("-listen: the lab can create tokens, approve calls, and write files, so beyond loopback it needs sign-in: pass -oidc-issuer and -public-url (or listen on 127.0.0.1)")
	}
	abs, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	if info, err := os.Stat(abs); err != nil || !info.IsDir() {
		return fmt.Errorf("-dir %s: not a directory (create it, or point at the repository's scenarios/)", abs)
	}

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	spans := lab.NewSpanRecorder(500)
	spans.Install()
	api := &labapi.Server{WS: &lab.Workspace{Dir: abs}, Spans: spans, Log: log, Version: gateway.Version}
	if *oidcIssuer != "" {
		auth, closeAuth, err := labAuth(ctx, labAuthFlags{
			publicURL: *publicURL, issuer: *oidcIssuer, clientID: *oidcClientID, secretEnv: *oidcSecretEnv,
			backchannel: *oidcBackchannel, policyConfig: *policyConfig, sessionKeyEnv: *sessionKeyEnv,
		}, log)
		if err != nil {
			return err
		}
		defer closeAuth()
		api.Auth = auth
	} else if *publicURL != "" || *policyConfig != "" {
		return errors.New("-public-url and -policy-config go with -oidc-issuer (sign-in)")
	}

	mux := http.NewServeMux()
	h := api.Handler()
	mux.Handle("/api/", h)
	mux.Handle("/auth/", h)
	mux.Handle("/", labui.Handler())
	if !labui.Built() {
		log.Warn("this binary has no web console (build it with make lab-ui); the API works without it")
	}

	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	where := "http://" + ln.Addr().String()
	mode := "local (loopback, no sign-in)"
	if api.Auth != nil {
		where, mode = api.Auth.BaseURL.String(), "sign-in with "+*oidcIssuer
	}
	log.Info("scenario lab", "url", where, "mode", mode, "api", where+"/api/v1/openapi.yaml", "workspace", abs)
	return serveUntilDone(ctx, ln, mux)
}

type labAuthFlags struct {
	publicURL, issuer, clientID, secretEnv, backchannel, policyConfig, sessionKeyEnv string
}

// labAuth sets up sign-in and the lab policy.
func labAuth(ctx context.Context, f labAuthFlags, log *slog.Logger) (*labapi.Auth, func(), error) {
	if f.publicURL == "" {
		return nil, nil, errors.New("-oidc-issuer needs -public-url (the lab's URL as people reach it)")
	}
	base, err := url.Parse(strings.TrimRight(f.publicURL, "/"))
	if err != nil || (base.Scheme != "https" && base.Scheme != "http") || base.Host == "" {
		return nil, nil, fmt.Errorf("-public-url %q: want http(s)://host[:port]", f.publicURL)
	}
	if base.Scheme == "http" && base.Hostname() != "localhost" && base.Hostname() != "127.0.0.1" {
		log.Warn("the lab's public URL isn't https; session cookies will travel unencrypted", "url", base.String())
	}
	secret := os.Getenv(f.secretEnv)
	if secret == "" {
		return nil, nil, fmt.Errorf("-oidc-issuer: the client secret in $%s is empty", f.secretEnv)
	}
	key := make([]byte, 32)
	if f.sessionKeyEnv != "" {
		if key, err = base64.StdEncoding.DecodeString(os.Getenv(f.sessionKeyEnv)); err != nil || len(key) < 32 {
			return nil, nil, fmt.Errorf("-session-key-env: $%s must be base64 of 32 or more bytes", f.sessionKeyEnv)
		}
	} else if _, err := rand.Read(key); err != nil {
		return nil, nil, err
	}

	var cfg []byte
	if f.policyConfig != "" {
		if cfg, err = policy.LoadOPAConfig(f.policyConfig); err != nil {
			return nil, nil, err
		}
	} else {
		// Writ's own Rego and settings, built into this binary.
		tarball, _, err := policy.BuildBundleFS(policies.FS)
		if err != nil {
			return nil, nil, err
		}
		dir, err := os.MkdirTemp("", "writ-lab-policy-")
		if err != nil {
			return nil, nil, err
		}
		path := filepath.Join(dir, "bundle.tar.gz")
		if err := os.WriteFile(path, tarball, 0o600); err != nil {
			return nil, nil, err
		}
		cfg = []byte("bundles:\n  writ:\n    resource: file://" + path + "\n")
		log.Info("lab policy: Writ's built-in policy (who may use the lab: data.writ.lab_access in policies/writ/data.json)")
	}
	octx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	opa, err := policy.NewOPA(octx, cfg, "writ-lab")
	if err != nil {
		return nil, nil, err
	}
	provider := &oidc.Provider{
		Issuer: f.issuer, ClientID: f.clientID, ClientSecret: secret,
		RedirectURL: base.String() + "/auth/callback", Backchannel: f.backchannel,
	}
	return &labapi.Auth{BaseURL: base, Login: provider, Policy: opa, Key: key, Log: log},
		func() { opa.Close(context.Background()) }, nil
}
