// Command writ is the Writ gateway and its operator CLI.
//
//	writ serve -upstream-url http://localhost:8090/mcp -listen :8790
//	writ serve -upstream-cmd ./bin/fakemcp            # stdio, for local MCP clients
//	RENDER_API_KEY=rnd_... writ serve -upstream-preset render -listen :8792
package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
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

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/approval"
	"github.com/brian-schoonmaker/writ/internal/approvalweb"
	"github.com/brian-schoonmaker/writ/internal/audit"
	"github.com/brian-schoonmaker/writ/internal/exchange"
	"github.com/brian-schoonmaker/writ/internal/gateway"
	"github.com/brian-schoonmaker/writ/internal/identity"
	"github.com/brian-schoonmaker/writ/internal/k8sapi"
	"github.com/brian-schoonmaker/writ/internal/k8sapprove"
	"github.com/brian-schoonmaker/writ/internal/k8sauth"
	"github.com/brian-schoonmaker/writ/internal/notify"
	"github.com/brian-schoonmaker/writ/internal/oidc"
	"github.com/brian-schoonmaker/writ/internal/policy"
	"github.com/brian-schoonmaker/writ/internal/privilege"
	"github.com/brian-schoonmaker/writ/internal/render"
	"github.com/brian-schoonmaker/writ/internal/telemetry"
	"github.com/brian-schoonmaker/writ/internal/upstream"
)

const usage = `usage: writ <command> [flags]

commands:
  serve    run the gateway in front of one upstream MCP server
  audit    inspect the audit log (writ audit tail)
  policy     test, build, serve, and evaluate policy bundles
  token      issue, list, and revoke agent tokens
  report     least-privilege report: granted vs. used, with suggestions
  approvals  list calls waiting for approval
  approvals-site  serve the approvals site for every gateway in a Kubernetes cluster
  approve    approve a waiting call (writ approve <id>)
  deny       deny a waiting call (writ deny <id>)
  version  print the version

Run "writ <command> -h" for a command's flags.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "serve":
		err = serve(os.Args[2:])
	case "audit":
		err = auditCmd(os.Args[2:])
	case "policy":
		err = policyCmd(os.Args[2:])
	case "token":
		err = tokenCmd(os.Args[2:])
	case "report":
		err = reportCmd(os.Args[2:])
	case "approvals-site":
		err = approvalsSite(os.Args[2:])
	case "approvals":
		err = approvalsCmd(os.Args[2:])
	case "approve":
		err = resolveCmd("approve", os.Args[2:])
	case "deny":
		err = resolveCmd("deny", os.Args[2:])
	case "version":
		fmt.Println("writ", gateway.Version)
	case "-h", "--help", "help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "writ: unknown command %q\n\n%s", os.Args[1], usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "writ:", err)
		os.Exit(1)
	}
}

func serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	listen := fs.String("listen", "", "serve streamable HTTP on this address (e.g. :8790); empty means stdio")
	upURL := fs.String("upstream-url", "", "upstream MCP endpoint (streamable HTTP)")
	upCmd := fs.String("upstream-cmd", "", "upstream MCP command (stdio), e.g. ./bin/fakemcp")
	upName := fs.String("upstream-name", "", "name for the upstream in logs and errors (default: preset name or \"upstream\")")
	upPreset := fs.String("upstream-preset", "", "adapter preset: \"render\" (Render MCP; key from $RENDER_API_KEY)")
	upTokenEnv := fs.String("upstream-token-env", "", "send the token in this environment variable to the upstream as a bearer token (HTTP only)")
	upTokenFile := fs.String("upstream-token-file", "", "send the token in this file, re-read when it changes (rotation without restart: Kubernetes Secret volumes, Vault Agent)")
	upOAuthURL := fs.String("upstream-oauth-token-url", "", "get short-lived upstream credentials from this OAuth 2.0 token endpoint (client credentials grant)")
	upOAuthID := fs.String("upstream-oauth-client-id", "", "client ID for -upstream-oauth-token-url")
	upOAuthSecretEnv := fs.String("upstream-oauth-client-secret-env", "WRIT_UPSTREAM_CLIENT_SECRET", "environment variable holding the client secret for -upstream-oauth-token-url")
	upOAuthScope := fs.String("upstream-oauth-scope", "", "scope to request from -upstream-oauth-token-url")
	readyTimeout := fs.Duration("ready-timeout", 60*time.Second, "how long to wait for the upstream at startup")
	auditDB := fs.String("audit-db", "", "record every tool call in this SQLite file (empty disables auditing)")
	auditKey := fs.String("audit-key", "", "sign the audit log's hash chain with this Ed25519 key, created if missing (default: audit-signing.key next to -audit-db; keep it on another volume in production)")
	auditHeadEvery := fs.Duration("audit-head-interval", time.Minute, "log the audit chain's head this often (when it changed), so log shipping keeps a copy elsewhere")
	adminListen := fs.String("admin-listen", "", "serve the admin API (/audit/events, /healthz) on this address, e.g. 127.0.0.1:9790")
	identityDir := fs.String("identity-dir", "", "issue and verify agent tokens; keeps signing.key and tokens.db here (empty: tokens are rejected)")
	k8sExchange := fs.String("k8s-token-exchange", "", "serve RFC 8693 token exchange at /token for the Kubernetes ServiceAccounts in this grants file (in a pod; needs -identity-dir)")
	approvalTimeout := fs.Duration("approval-timeout", 2*time.Minute, "how long a call waits for approval when the policy doesn't say")
	approvalMax := fs.Duration("approval-max-timeout", time.Hour, "longest any call may wait for approval")
	approvalsListen := fs.String("approvals-listen", "", "serve the approvals site (SSO sign-in, shareable request links) on this address, e.g. :8795; needs -oidc-issuer and -policy-config")
	approvalsURL := fs.String("approvals-url", "", "the approvals site's public URL, used in links and as the OIDC redirect base (default http://localhost<port of -approvals-listen>)")
	oidcIssuer := fs.String("oidc-issuer", "", "OpenID Connect issuer approvers sign in with (Google, Okta, Entra ID, Dex, writ-dev idp)")
	oidcClientID := fs.String("oidc-client-id", "writ", "OAuth client ID registered with the OIDC issuer")
	oidcSecretEnv := fs.String("oidc-client-secret-env", "WRIT_OIDC_CLIENT_SECRET", "environment variable holding the OAuth client secret")
	oidcBackchannel := fs.String("oidc-backchannel", "", "reach the issuer at this base URL for server-to-server calls when it differs from what browsers use (e.g. http://idp:8796 in Docker)")
	k8sApprovals := fs.Bool("k8s-approvals", false, "store approval requests as Kubernetes AccessRequests in the pod's namespace, decided on the cluster's approvals site (in a pod)")
	webhookEnv := fs.String("approvals-webhook-env", "", "post approval requests and decisions to the Slack-compatible incoming webhook URL in this environment variable")
	policyConfig := fs.String("policy-config", "", "OPA configuration file naming the policy bundle (empty disables policy); ${VAR} is expanded from the environment")
	otelEndpoint := fs.String("otel-endpoint", "", "export OpenTelemetry traces over OTLP/HTTP to this URL, e.g. http://localhost:4318 (default: $OTEL_EXPORTER_OTLP_ENDPOINT; tracing is off if neither is set)")
	otelService := fs.String("otel-service", "", "service.name on exported traces (default: writ-<upstream>)")
	verbose := fs.Bool("v", false, "log every forwarded call")
	_ = fs.Parse(args)

	level := slog.LevelInfo
	if *verbose {
		level = slog.LevelDebug
	}
	// stdout carries the MCP protocol in stdio mode, so logs go to stderr.
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))

	creds, err := credentialSource(credentialFlags{
		tokenEnv: *upTokenEnv, tokenFile: *upTokenFile,
		oauthURL: *upOAuthURL, oauthID: *upOAuthID, oauthSecretEnv: *upOAuthSecretEnv, oauthScope: *upOAuthScope,
	}, log)
	if err != nil {
		return err
	}
	up, err := newUpstream(upstreamFlags{
		name: *upName, preset: *upPreset, url: *upURL, cmd: *upCmd, tokenEnv: *upTokenEnv, creds: creds,
	})
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	service := *otelService
	if service == "" {
		service = "writ-" + up.Name()
	}
	shutdownTracing, tracing, err := telemetry.Setup(ctx, service, *otelEndpoint)
	if err != nil {
		return fmt.Errorf("tracing: %w", err)
	}
	defer func() {
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = shutdownTracing(sctx)
	}()
	if tracing {
		log.Info("tracing enabled", "service", service)
	}

	gw := gateway.New(up, log)
	defer func() { _ = gw.Close() }()
	if *upPreset == "render" {
		gw.SetProfile(render.Profile())
		gw.SetResolver(render.NewResolver(30 * time.Second))
	}

	var auditLog audit.Log
	if *auditDB != "" {
		keyPath := *auditKey
		if keyPath == "" {
			keyPath = filepath.Join(filepath.Dir(*auditDB), "audit-signing.key")
		}
		// The file first, so an unusable audit path is reported as such.
		db, err := audit.Open(*auditDB)
		if err != nil {
			return err
		}
		key, err := identity.LoadOrCreateKey(keyPath)
		if err != nil {
			_ = db.Close()
			return fmt.Errorf("audit signing key: %w", err)
		}
		db.SetSigningKey(key)
		if n, err := db.SealOpen(ctx); err != nil {
			_ = db.Close()
			return fmt.Errorf("seal unfinished audit events: %w", err)
		} else if n > 0 {
			log.Warn("sealed audit events left unfinished by an earlier run", "count", n)
		}
		defer func() {
			log.Info("audit head", "head", db.Head().String())
			_ = db.Close()
		}()
		go publishHead(ctx, db, *auditHeadEvery, log)
		auditLog = db
		gw.EnableAudit(db)
		log.Info("audit log enabled", "path", *auditDB, "head", db.Head().String(), "signing_key", keyPath)
	} else {
		log.Warn("audit log disabled; pass -audit-db to record tool calls")
	}
	// After EnableAudit: outermost, so audit events record the trace ID.
	gw.Server().AddReceivingMiddleware(telemetry.Middleware(up.Name()))

	var issuer *identity.Issuer
	if *identityDir != "" {
		issuer, err = identity.Open(filepath.Join(*identityDir, "signing.key"), filepath.Join(*identityDir, "tokens.db"), "writ:"+up.Name())
		if err != nil {
			return err
		}
		defer func() { _ = issuer.Close() }()
		log.Info("agent tokens enabled", "audience", issuer.Audience())
	}

	// Approvals are resolved on the approvals site or through the admin API;
	// with neither, calls that need approval are denied.
	var approvals *approval.Store
	switch {
	case *k8sApprovals && (*approvalsListen != "" || *webhookEnv != ""):
		return errors.New("-k8s-approvals: the cluster's approvals site (writ approvals-site) serves the site and sends notifications; drop -approvals-listen and -approvals-webhook-env")
	case *k8sApprovals:
		kube, err := k8sapi.InCluster()
		if err != nil {
			return err
		}
		queue := k8sapprove.NewQueue(kube)
		// On SIGTERM, end waiting calls first so their AccessRequests say
		// Canceled and the HTTP server can drain.
		go func() { <-ctx.Done(); queue.Close() }()
		gw.EnableApprovals(queue, *approvalTimeout, *approvalMax)
		log.Info("approval requests stored as AccessRequests", "namespace", kube.Namespace)
	case *adminListen != "" || *approvalsListen != "":
		approvals = approval.NewStore()
	}
	if *adminListen != "" {
		if err := startAdmin(ctx, *adminListen, up, auditLog, approvals, issuer, log); err != nil {
			return err
		}
	}

	var tokenExchange http.Handler
	if *k8sExchange != "" {
		if issuer == nil {
			return errors.New("-k8s-token-exchange needs -identity-dir to issue tokens")
		}
		kube, err := k8sapi.InCluster()
		if err != nil {
			return err
		}
		grants, err := exchange.LoadGrants(*k8sExchange)
		if err != nil {
			return err
		}
		tokenExchange = &exchange.Handler{
			Issuer:   issuer,
			Verifier: &k8sauth.Verifier{API: kube, Audience: issuer.Audience()},
			Grants:   grants,
			Log:      log,
		}
		log.Info("token exchange enabled", "path", "/token", "audience", issuer.Audience(), "grants", len(grants))
	}

	readyCtx, cancel := context.WithTimeout(ctx, *readyTimeout)
	defer cancel()

	var opa *policy.OPA
	if *policyConfig != "" {
		cfg, err := policy.LoadOPAConfig(*policyConfig)
		if err != nil {
			return err
		}
		log.Info("loading policy bundle", "config", *policyConfig)
		engine, err := policy.NewOPA(readyCtx, cfg, "writ-"+up.Name())
		if err != nil {
			return err
		}
		defer engine.Close(context.WithoutCancel(ctx))
		gw.EnablePolicy(engine)
		log.Info("policy enabled")
		opa = engine
	} else {
		log.Warn("policy disabled; pass -policy-config to enforce policy")
	}

	if approvals != nil {
		var queue approval.Queue = approvals
		var link func(string) string
		if *approvalsListen != "" {
			site, err := newApprovalsSite(approvalsFlags{
				listen: *approvalsListen, url: *approvalsURL, issuer: *oidcIssuer, clientID: *oidcClientID,
				secretEnv: *oidcSecretEnv, backchannel: *oidcBackchannel,
			}, approvalweb.Memory{S: approvals}, opa, log)
			if err != nil {
				return err
			}
			site.Dashboard = newDashboard(up, auditLog, issuer)
			ln, err := net.Listen("tcp", *approvalsListen)
			if err != nil {
				return err
			}
			log.Info("serving the approvals site", "addr", *approvalsListen, "url", site.BaseURL.String(), "oidc_issuer", *oidcIssuer)
			go func() {
				if err := serveUntilDone(ctx, ln, site.Handler()); err != nil {
					log.Error("approvals site stopped", "error", err)
				}
			}()
			link = site.Link
		}
		if *webhookEnv != "" {
			hook := os.Getenv(*webhookEnv)
			if hook == "" {
				return fmt.Errorf("-approvals-webhook-env: %s is not set", *webhookEnv)
			}
			queue = &approval.Notifying{Queue: approvals, Notifier: &notify.Webhook{URL: hook}, Link: link, Log: log}
			log.Info("approval notifications enabled", "webhook_env", *webhookEnv)
		}
		gw.EnableApprovals(queue, *approvalTimeout, *approvalMax)
	} else if *webhookEnv != "" {
		return errors.New("-approvals-webhook-env needs -approvals-listen or -admin-listen (somewhere to approve)")
	}

	if err := gw.WaitReady(readyCtx); err != nil {
		return err
	}

	if *listen == "" {
		log.Info("serving MCP over stdio")
		return gw.Server().Run(ctx, &mcp.StdioTransport{})
	}
	return serveHTTP(ctx, *listen, gw, issuer, tokenExchange, log)
}

type upstreamFlags struct {
	name, preset, url, cmd, tokenEnv string
	creds                            upstream.CredentialSource // from credentialSource; nil: none, or the preset's default
}

type credentialFlags struct {
	tokenEnv, tokenFile, oauthURL, oauthID, oauthSecretEnv, oauthScope string
}

// credentialSource builds the upstream credential from at most one of the
// -upstream-token-env, -upstream-token-file, and -upstream-oauth-* flags.
func credentialSource(f credentialFlags, log *slog.Logger) (upstream.CredentialSource, error) {
	set := 0
	for _, v := range []string{f.tokenEnv, f.tokenFile, f.oauthURL} {
		if v != "" {
			set++
		}
	}
	if set > 1 {
		return nil, errors.New("use one of -upstream-token-env, -upstream-token-file, or -upstream-oauth-token-url")
	}
	switch {
	case f.tokenFile != "":
		return &upstream.FileToken{Path: f.tokenFile, Log: log}, nil
	case f.oauthURL != "":
		secret := os.Getenv(f.oauthSecretEnv)
		if f.oauthID == "" || secret == "" {
			return nil, fmt.Errorf("-upstream-oauth-token-url needs -upstream-oauth-client-id and the secret in $%s", f.oauthSecretEnv)
		}
		return &upstream.OAuthToken{TokenURL: f.oauthURL, ClientID: f.oauthID, ClientSecret: secret, Scope: f.oauthScope, Log: log}, nil
	case f.tokenEnv != "":
		return upstream.EnvToken{Var: f.tokenEnv}, nil
	}
	return nil, nil
}

func newUpstream(f upstreamFlags) (upstream.Upstream, error) {
	if f.url != "" && f.cmd != "" {
		return nil, errors.New("use either -upstream-url or -upstream-cmd, not both")
	}

	var up upstream.Upstream
	switch f.preset {
	case "render":
		if f.cmd != "" {
			// A local Render MCP stand-in over stdio (e.g. "rendersim" with
			// RENDERSIM_STDIO=1): Render's tool profile and resolver still apply.
			if f.creds != nil {
				return nil, errors.New("-upstream-preset render with -upstream-cmd takes no credentials")
			}
			name := f.name
			if name == "" {
				name = render.UpstreamName
			}
			return upstream.NewCommand(name, f.cmd)
		}
		r := render.NewUpstream(render.Options{Endpoint: f.url, TokenEnv: f.tokenEnv, Credentials: f.creds})
		if f.name != "" {
			r.ID = f.name
		}
		up = r
	case "":
		name := f.name
		if name == "" {
			name = "upstream"
		}
		switch {
		case f.url != "":
			up = &upstream.HTTP{ID: name, Endpoint: f.url, Credentials: f.creds}
		case f.cmd != "":
			if f.creds != nil {
				return nil, errors.New("upstream credentials need an HTTP upstream (-upstream-url)")
			}
			c, err := upstream.NewCommand(name, f.cmd)
			if err != nil {
				return nil, err
			}
			up = c
		default:
			return nil, errors.New("one of -upstream-url, -upstream-cmd, or -upstream-preset is required")
		}
	default:
		return nil, fmt.Errorf("unknown -upstream-preset %q (known: render)", f.preset)
	}

	// Fail fast on a missing credential instead of retrying at startup.
	if h, ok := up.(*upstream.HTTP); ok && h.Credentials != nil {
		if _, err := h.Credentials.Token(context.Background()); err != nil {
			return nil, fmt.Errorf("upstream %s credentials: %w", h.ID, err)
		}
	}
	return up, nil
}

func serveHTTP(ctx context.Context, addr string, gw *gateway.Gateway, issuer *identity.Issuer, tokenExchange http.Handler, log *slog.Logger) error {
	mux := http.NewServeMux()
	// JSONResponse keeps responses readable with curl (no SSE framing).
	var mcpHandler http.Handler = mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return gw.Server() },
		&mcp.StreamableHTTPOptions{JSONResponse: true},
	)
	if issuer != nil {
		mcpHandler = issuer.Middleware(mcpHandler)
	} else {
		mcpHandler = rejectTokens(mcpHandler)
	}
	mux.Handle("/mcp", mcpHandler)
	if tokenExchange != nil {
		mux.Handle("/token", tokenExchange)
	}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintln(w, "ok")
	})

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	log.Info("serving MCP over streamable HTTP", "addr", addr, "path", "/mcp")
	return serveUntilDone(ctx, ln, mux)
}

// rejectTokens refuses credentials a gateway without an issuer can't check,
// rather than silently treating the caller as anonymous.
func rejectTokens(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
			http.Error(w, "this gateway does not issue or accept agent tokens (start writ serve with -identity-dir)", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// startAdmin serves the admin API in the background. It binds synchronously
// so a busy port fails startup instead of surfacing later.
func startAdmin(ctx context.Context, addr string, up upstream.Upstream, l audit.Log, approvals *approval.Store, issuer *identity.Issuer, log *slog.Logger) error {
	upstreamName := up.Name()
	mux := http.NewServeMux()
	// The upstream credential's source, fingerprint, and expiry (never the
	// credential itself).
	if h, ok := up.(*upstream.HTTP); ok {
		if d, ok := h.Credentials.(upstream.Describer); ok {
			mux.HandleFunc("GET /credentials", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"upstream": upstreamName, "credential": d.Status()})
			})
		}
	}
	// Nil with -k8s-approvals: requests are AccessRequests, decided on the
	// cluster's approvals site.
	if approvals != nil {
		approval.Register(mux, approvals)
	}
	if issuer != nil {
		issuer.Register(mux)
	}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintln(w, "ok")
	})
	if l != nil && issuer != nil {
		mux.Handle("GET /report/privileges", privilege.Handler(upstreamName, l,
			func(ctx context.Context) ([]identity.Record, error) { return issuer.List(ctx, true) }, time.Now))
	}
	if db, ok := l.(*audit.SQLite); ok {
		audit.RegisterChain(mux, db)
	}
	if l != nil {
		mux.Handle("GET /audit/events", audit.Handler(l))
	} else {
		mux.HandleFunc("GET /audit/events", func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "audit log disabled (start writ serve with -audit-db)", http.StatusNotFound)
		})
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("admin listener: %w", err)
	}
	log.Info("serving admin API", "addr", addr)
	go func() {
		if err := serveUntilDone(ctx, ln, mux); err != nil {
			log.Error("admin API stopped", "error", err)
		}
	}()
	return nil
}

// serveUntilDone serves h on ln until ctx ends, then shuts down gracefully.
func serveUntilDone(ctx context.Context, ln net.Listener, h http.Handler) error {
	hs := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		// ctx is already canceled here; give in-flight requests a grace period.
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = hs.Shutdown(shutdownCtx)
	}()
	if err := hs.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

type approvalsFlags struct {
	listen, url, issuer, clientID, secretEnv, backchannel string
}

// newApprovalsSite configures the approvals site.
func newApprovalsSite(f approvalsFlags, store approvalweb.Store, opa *policy.OPA, log *slog.Logger) (*approvalweb.Server, error) {
	if opa == nil {
		return nil, errors.New("the approvals site needs -policy-config: policy decides who may approve")
	}
	if f.issuer == "" {
		return nil, errors.New("the approvals site needs -oidc-issuer: approvers sign in with SSO")
	}
	secret := os.Getenv(f.secretEnv)
	if secret == "" {
		return nil, fmt.Errorf("the approvals site: the OIDC client secret variable %s is not set", f.secretEnv)
	}
	if f.url == "" {
		_, port, err := net.SplitHostPort(f.listen)
		if err != nil {
			return nil, fmt.Errorf("approvals listen address %q: %w", f.listen, err)
		}
		f.url = "http://localhost:" + port
	}
	base, err := url.Parse(strings.TrimRight(f.url, "/"))
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return nil, fmt.Errorf("approvals URL %q must be an http(s) URL", f.url)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	return &approvalweb.Server{
		BaseURL: base,
		Issuer:  f.issuer,
		Login: &oidc.Provider{
			Issuer: f.issuer, ClientID: f.clientID, ClientSecret: secret,
			RedirectURL: base.String() + "/callback", Backchannel: f.backchannel,
		},
		Store:  store,
		Policy: opa,
		Key:    key,
		Log:    log,
	}, nil
}

// approvalsSite runs the approvals site on its own, over the cluster's
// AccessRequests (writ approvals-site, in a pod).
func approvalsSite(args []string) error {
	fs := flag.NewFlagSet("approvals-site", flag.ExitOnError)
	listen := fs.String("listen", ":8795", "listen address")
	siteURL := fs.String("url", "", "the site's public URL (links, OIDC redirect base)")
	issuer := fs.String("oidc-issuer", "", "OpenID Connect issuer approvers sign in with")
	clientID := fs.String("oidc-client-id", "writ", "OAuth client ID")
	secretEnv := fs.String("oidc-client-secret-env", "WRIT_OIDC_CLIENT_SECRET", "environment variable holding the OAuth client secret")
	backchannel := fs.String("oidc-backchannel", "", "reach the issuer at this base URL for server-to-server calls")
	policyConfig := fs.String("policy-config", "", "OPA configuration naming the policy bundle (decides who may approve)")
	webhookEnv := fs.String("webhook-env", "", "post requests and decisions to the Slack-compatible webhook URL in this environment variable")
	_ = fs.Parse(args)
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *policyConfig == "" {
		return errors.New("-policy-config is required: policy decides who may approve")
	}
	cfg, err := policy.LoadOPAConfig(*policyConfig)
	if err != nil {
		return err
	}
	readyCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	opa, err := policy.NewOPA(readyCtx, cfg, "writ-approvals")
	if err != nil {
		return err
	}
	defer opa.Close(context.WithoutCancel(ctx))

	kube, err := k8sapi.InCluster()
	if err != nil {
		return err
	}
	store := &k8sapprove.Store{API: kube}
	site, err := newApprovalsSite(approvalsFlags{listen: *listen, url: *siteURL, issuer: *issuer, clientID: *clientID, secretEnv: *secretEnv, backchannel: *backchannel}, store, opa, log)
	if err != nil {
		return err
	}
	if hook := os.Getenv(*webhookEnv); *webhookEnv != "" && hook == "" {
		log.Info("approval notifications disabled: webhook variable is empty", "webhook_env", *webhookEnv)
	} else if *webhookEnv != "" {
		go (&approval.Poller{List: store.List, Notifier: &notify.Webhook{URL: hook}, Link: site.Link, Log: log}).Run(ctx)
		log.Info("approval notifications enabled", "webhook_env", *webhookEnv)
	}
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	log.Info("serving the approvals site for the cluster's AccessRequests", "addr", *listen, "url", site.BaseURL.String(), "oidc_issuer", *issuer)
	return serveUntilDone(ctx, ln, site.Handler())
}

// newDashboard gives the gateway's own approvals site a dashboard: its audit
// log, least-privilege report, and upstream credential. Nil without an
// audit log.
func newDashboard(up upstream.Upstream, l audit.Log, issuer *identity.Issuer) *approvalweb.Dashboard {
	if l == nil {
		return nil
	}
	d := &approvalweb.Dashboard{
		Upstream: up.Name(),
		Events: func(ctx context.Context, n int) ([]audit.Event, error) {
			return l.List(ctx, audit.Query{Limit: n})
		},
		Counts: func(ctx context.Context, since time.Time) (approvalweb.Counts, error) {
			return approvalweb.CountEvents(func(fn func(audit.Event)) error { return audit.Each(ctx, l, fn) }, since)
		},
		Report: func(ctx context.Context) (privilege.Report, error) {
			tokens := func(context.Context) ([]identity.Record, error) { return nil, nil }
			if issuer != nil {
				tokens = func(ctx context.Context) ([]identity.Record, error) { return issuer.List(ctx, true) }
			}
			return privilege.Build(ctx, up.Name(), l, tokens, 14*24*time.Hour, time.Now)
		},
	}
	if h, ok := up.(*upstream.HTTP); ok {
		if desc, ok := h.Credentials.(upstream.Describer); ok {
			d.Credential = func() *upstream.CredentialStatus { st := desc.Status(); return &st }
		}
	}
	return d
}

// publishHead logs the audit chain's head whenever it moved, so a copy
// lives outside the audit file (log shipping, OTel logs). With one,
// `writ audit verify -head` proves newer events weren't deleted.
func publishHead(ctx context.Context, db *audit.SQLite, every time.Duration, log *slog.Logger) {
	if every <= 0 {
		return
	}
	t := time.NewTicker(every)
	defer t.Stop()
	last := db.Head()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if h := db.Head(); h != last {
				log.Info("audit head", "head", h.String())
				last = h
			}
		}
	}
}
