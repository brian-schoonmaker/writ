package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/adminapi"
	"github.com/brian-schoonmaker/writ/internal/approval"
	"github.com/brian-schoonmaker/writ/internal/approvalweb"
	"github.com/brian-schoonmaker/writ/internal/audit"
	"github.com/brian-schoonmaker/writ/internal/exchange"
	"github.com/brian-schoonmaker/writ/internal/gateway"
	"github.com/brian-schoonmaker/writ/internal/httpx"
	"github.com/brian-schoonmaker/writ/internal/identity"
	"github.com/brian-schoonmaker/writ/internal/k8sapi"
	"github.com/brian-schoonmaker/writ/internal/k8sapprove"
	"github.com/brian-schoonmaker/writ/internal/k8sauth"
	"github.com/brian-schoonmaker/writ/internal/notify"
	"github.com/brian-schoonmaker/writ/internal/policy"
	"github.com/brian-schoonmaker/writ/internal/stack"
	"github.com/brian-schoonmaker/writ/internal/telemetry"
	"github.com/brian-schoonmaker/writ/internal/webui"
)

// serve runs a gateway in front of one upstream.
func serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	listen := fs.String("listen", "", "serve streamable HTTP on this address (e.g. :8790); empty means stdio")
	upURL := fs.String("upstream-url", "", "upstream MCP endpoint (streamable HTTP)")
	upCmd := fs.String("upstream-cmd", "", "upstream MCP command (stdio), e.g. './bin/writ-dev fake'")
	upEnv := fs.String("upstream-env", "", "comma-separated environment variables to pass to -upstream-cmd, which otherwise gets only PATH, HOME, and the like")
	upName := fs.String("upstream-name", "", "name for the upstream in logs and errors (default: preset name or \"upstream\")")
	upPreset := fs.String("upstream-preset", "", "adapter preset: \"render\" (Render MCP; key from $RENDER_API_KEY)")
	upTokenEnv := fs.String("upstream-token-env", "", "send the token in this environment variable to the upstream as a bearer token (HTTP only)")
	upTokenFile := fs.String("upstream-token-file", "", "send the token in this file, re-read when it changes (rotation without restart: Kubernetes Secret volumes, Vault Agent)")
	upOAuthURL := fs.String("upstream-oauth-token-url", "", "get short-lived upstream credentials from this OAuth 2.0 token endpoint (client credentials grant)")
	upOAuthID := fs.String("upstream-oauth-client-id", "", "client ID for -upstream-oauth-token-url")
	upOAuthSecretEnv := fs.String("upstream-oauth-client-secret-env", "WRIT_UPSTREAM_CLIENT_SECRET", "environment variable holding the client secret for -upstream-oauth-token-url")
	upOAuthScope := fs.String("upstream-oauth-scope", "", "scope to request from -upstream-oauth-token-url")
	toolClasses := map[string]policy.Class{}
	fs.Func("upstream-tool-class", "say what a tool does, as `NAME=CLASS` with class read, write, or destructive, over what the upstream says; repeat for more tools (tools nobody describes are denied)", func(v string) error {
		return addToolClass(toolClasses, v)
	})
	toolsFile := fs.String("tools-file", "", "the tool definitions an operator has accepted, created at the first start (default: tools.json in -identity-dir); new and changed tools are held until accepted (writ tools)")
	toolsEvery := fs.Duration("tools-check-interval", time.Minute, "how often to look for changes to the upstream's tools (0: only when connecting to it, and after an approval)")
	readyTimeout := fs.Duration("ready-timeout", 60*time.Second, "how long to wait for the upstream at startup")
	auditDB := fs.String("audit-db", "", "record every tool call in this SQLite file (empty disables auditing)")
	auditKey := fs.String("audit-key", "", "sign the audit log's hash chain with this Ed25519 key, created if missing (default: audit-signing.key next to -audit-db; keep it on another volume in production)")
	auditHeadEvery := fs.Duration("audit-head-interval", time.Minute, "log the audit chain's head this often (when it changed), so log shipping keeps a copy elsewhere")
	adminListen := fs.String("admin-listen", "", "serve the admin API (tokens, approvals, audit log) on this address, e.g. 127.0.0.1:9790")
	adminTokenFile := fs.String("admin-token-file", "", "the token the admin API demands, created if missing (default: "+adminapi.TokenFile+" in -identity-dir, or next to -audit-db); $"+adminapi.TokenEnv+" takes precedence")
	identityDir := fs.String("identity-dir", "", "issue and verify agent tokens; keeps signing.key and tokens.db here (empty: tokens are rejected)")
	k8sExchange := fs.String("k8s-token-exchange", "", "serve RFC 8693 token exchange at /token for the Kubernetes ServiceAccounts in this grants file (in a pod; needs -identity-dir)")
	approvalTimeout := fs.Duration("approval-timeout", 2*time.Minute, "how long a call waits for approval when the policy doesn't say")
	approvalMax := fs.Duration("approval-max-timeout", time.Hour, "longest any call may wait for approval")
	callsPerMinute := fs.Int("agent-calls-per-minute", 300, "how many calls each agent may make a minute, counted per person it acts for; callers without a token share one count (0: no limit)")
	waitingApprovals := fs.Int("agent-waiting-approvals", 10, "how many calls each agent may have waiting for approval, counted the same way (0: no limit)")
	approvalsListen := fs.String("approvals-listen", "", "serve the approvals site (SSO sign-in, shareable request links) on this address, e.g. :8795; needs -oidc-issuer and -policy-config")
	var sites webui.Sites
	fs.Var(&sites, "approvals-site-link", "on the approvals site, "+webui.SitesUsage)
	approvalsURL := fs.String("approvals-url", "", "the approvals site's public URL, used in links and as the OIDC redirect base (default http://localhost<port of -approvals-listen>)")
	oidcIssuer := fs.String("oidc-issuer", "", "OpenID Connect issuer approvers sign in with (Google, Okta, Entra ID, Dex, writ-dev idp)")
	oidcClientID := fs.String("oidc-client-id", "writ", "OAuth client ID registered with the OIDC issuer")
	oidcSecretEnv := fs.String("oidc-client-secret-env", "WRIT_OIDC_CLIENT_SECRET", "environment variable holding the OAuth client secret")
	oidcBackchannel := fs.String("oidc-backchannel", "", "reach the issuer at this base URL for server-to-server calls when it differs from what browsers use (e.g. http://idp:8796 in Docker)")
	k8sApprovals := fs.Bool("k8s-approvals", false, "store approval requests as Kubernetes AccessRequests in the pod's namespace, decided on the cluster's approvals site (in a pod)")
	webhookEnv := fs.String("approvals-webhook-env", "", "post approval requests and decisions to the Slack-compatible incoming webhook URL in this environment variable")
	policyConfig := fs.String("policy-config", "", "OPA configuration file naming the policy bundle; ${VAR} is expanded from the environment")
	noPolicy := fs.Bool("no-policy", false, "run without policy: every call is forwarded, whoever makes it")
	otelEndpoint := fs.String("otel-endpoint", "", "export OpenTelemetry traces over OTLP/HTTP to this URL, e.g. http://localhost:4318 (default: $OTEL_EXPORTER_OTLP_ENDPOINT; tracing is off if neither is set)")
	otelService := fs.String("otel-service", "", "service.name on exported traces (default: writ-<upstream>)")
	verbose := fs.Bool("v", false, "log every forwarded call")
	_ = fs.Parse(args)

	switch {
	case *k8sApprovals && (*approvalsListen != "" || *webhookEnv != ""):
		return errors.New("-k8s-approvals: the cluster's approvals site (writ approvals-site) serves the site and sends notifications; drop -approvals-listen and -approvals-webhook-env")
	case *webhookEnv != "" && *adminListen == "" && *approvalsListen == "":
		return errors.New("-approvals-webhook-env needs -approvals-listen or -admin-listen (somewhere to approve)")
	case *k8sExchange != "" && *identityDir == "":
		return errors.New("-k8s-token-exchange needs -identity-dir to issue tokens")
	}

	level := slog.LevelInfo
	if *verbose {
		level = slog.LevelDebug
	}
	// stdout carries the MCP protocol in stdio mode, so logs go to stderr.
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))

	// Before the upstream is set up: this removes $WRIT_ADMIN_TOKEN from the
	// environment, so not even -upstream-env can pass it to a child process.
	var adminToken string
	if *adminListen != "" {
		path := adminTokenPath(*adminTokenFile, *identityDir, *auditDB)
		var err error
		if adminToken, err = adminapi.ServerToken(path); err != nil {
			return err
		}
	}

	creds, err := credentialSource(credentialFlags{
		tokenEnv: *upTokenEnv, tokenFile: *upTokenFile,
		oauthURL: *upOAuthURL, oauthID: *upOAuthID, oauthSecretEnv: *upOAuthSecretEnv, oauthScope: *upOAuthScope,
	}, log)
	if err != nil {
		return err
	}
	var cmdEnv []string
	if *upEnv != "" {
		cmdEnv = strings.Split(*upEnv, ",")
	}
	up, err := newUpstream(upstreamFlags{
		name: *upName, preset: *upPreset, url: *upURL, cmd: *upCmd, cmdEnv: cmdEnv, tokenEnv: *upTokenEnv, creds: creds,
	})
	if err != nil {
		return err
	}

	switch {
	case *policyConfig == "" && !*noPolicy:
		return errors.New("-policy-config is required (or -no-policy, to forward every call from anyone)")
	case *policyConfig != "" && *noPolicy:
		return errors.New("use one of -policy-config or -no-policy, not both")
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

	readyCtx, cancel := context.WithTimeout(ctx, *readyTimeout)
	defer cancel()
	cfg := stack.Config{
		Upstream: up, Render: *upPreset == "render", ToolClasses: toolClasses,
		AuditDB: *auditDB, AuditKey: *auditKey, IdentityDir: *identityDir, ToolsFile: *toolsFile, Log: log,
		Limits: gateway.Limits{CallsPerMinute: *callsPerMinute, WaitingApprovals: *waitingApprovals},
	}
	if *auditDB == "" {
		log.Warn("audit log disabled; pass -audit-db to record tool calls")
	}
	if *policyConfig != "" {
		cfg.Policy = func(ctx context.Context) (*policy.OPA, error) {
			b, err := policy.LoadOPAConfig(*policyConfig)
			if err != nil {
				return nil, err
			}
			log.Info("loading policy bundle", "config", *policyConfig)
			return policy.NewOPA(ctx, b, "writ-"+up.Name())
		}
	} else {
		log.Warn("running with -no-policy: every call is forwarded, whoever makes it")
	}
	st, err := stack.Open(readyCtx, cfg)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	if st.Audit != nil {
		defer func() { log.Info("audit head", "head", st.Audit.Head().String()) }()
		go publishHead(ctx, st.Audit, *auditHeadEvery, log)
	}

	var tokenExchange http.Handler
	if *k8sExchange != "" {
		if tokenExchange, err = newTokenExchange(*k8sExchange, st.Issuer, log); err != nil {
			return err
		}
	}

	// Calls that need approval wait as AccessRequests, or in this process
	// for the approvals site or the admin API. With none, they are denied.
	var waiting *approval.Store
	switch {
	case *k8sApprovals:
		kube, err := k8sapi.InCluster()
		if err != nil {
			return err
		}
		queue := k8sapprove.NewQueue(kube)
		// On SIGTERM, end waiting calls first so their AccessRequests say
		// Canceled and the HTTP server can drain.
		go func() { <-ctx.Done(); queue.Close() }()
		st.Gateway.EnableApprovals(queue, *approvalTimeout, *approvalMax)
		log.Info("approval requests stored as AccessRequests", "namespace", kube.Namespace)
	case *adminListen != "" || *approvalsListen != "":
		waiting = approval.NewStore()
		notifying := &approval.Notifying{Queue: waiting, Log: log}
		if *approvalsListen != "" {
			site, err := newApprovalsSite(approvalsFlags{
				listen: *approvalsListen, url: *approvalsURL, issuer: *oidcIssuer, clientID: *oidcClientID,
				secretEnv: *oidcSecretEnv, backchannel: *oidcBackchannel, sites: sites,
			}, approvalweb.Memory{S: waiting}, st.Policy, log)
			if err != nil {
				return err
			}
			site.Dashboard = newDashboard(up, st)
			if err := serveInBackground(ctx, "approvals site", *approvalsListen, site.Handler(), log); err != nil {
				return err
			}
			log.Info("serving the approvals site", "addr", *approvalsListen, "url", site.BaseURL.String(), "oidc_issuer", *oidcIssuer)
			notifying.Link = site.Link
		}
		var queue approval.Queue = waiting
		if *webhookEnv != "" {
			hook := os.Getenv(*webhookEnv)
			if hook == "" {
				return fmt.Errorf("-approvals-webhook-env: %s is not set", *webhookEnv)
			}
			notifying.Notifier = &notify.Webhook{URL: hook}
			queue = notifying
			log.Info("approval notifications enabled", "webhook_env", *webhookEnv)
		}
		st.Gateway.EnableApprovals(queue, *approvalTimeout, *approvalMax)
	}

	if *adminListen != "" {
		api := &adminapi.API{Token: adminToken, Upstream: up, Audit: st.Audit, Issuer: st.Issuer, Tools: st.Gateway, Approvals: waiting, Log: log}
		// With an approvals site, only people signed in there decide.
		if *approvalsListen == "" && st.Policy != nil {
			api.Approvers = st.Policy
		}
		if err := serveInBackground(ctx, "admin API", *adminListen, api.Handler(), log); err != nil {
			return err
		}
		log.Info("serving admin API", "addr", *adminListen, "token_file", adminTokenPath(*adminTokenFile, *identityDir, *auditDB))
		if !httpx.Loopback(*adminListen) {
			log.Warn("the admin API listens beyond this machine, over plain HTTP; publish it on loopback or a private network only", "addr", *adminListen)
		}
	}

	if err := st.Gateway.WaitReady(readyCtx); err != nil {
		return err
	}
	go st.Gateway.WatchTools(ctx, *toolsEvery)
	if *listen == "" {
		log.Info("serving MCP over stdio")
		return st.Gateway.Server().Run(ctx, &mcp.StdioTransport{})
	}
	return serveHTTP(ctx, *listen, st, tokenExchange, log)
}

// adminTokenPath is where the admin token lives: the flag, or next to the
// gateway's other state.
func adminTokenPath(flagValue, identityDir, auditDB string) string {
	switch {
	case flagValue != "":
		return flagValue
	case identityDir != "":
		return filepath.Join(identityDir, adminapi.TokenFile)
	case auditDB != "":
		return filepath.Join(filepath.Dir(auditDB), adminapi.TokenFile)
	}
	return ""
}

// newTokenExchange serves RFC 8693 token exchange for the ServiceAccounts in
// a grants file.
func newTokenExchange(grantsPath string, issuer *identity.Issuer, log *slog.Logger) (http.Handler, error) {
	kube, err := k8sapi.InCluster()
	if err != nil {
		return nil, err
	}
	grants, err := exchange.LoadGrants(grantsPath)
	if err != nil {
		return nil, err
	}
	log.Info("token exchange enabled", "path", "/token", "audience", issuer.Audience(), "grants", len(grants))
	return &exchange.Handler{
		Issuer:   issuer,
		Verifier: &k8sauth.Verifier{API: kube, Audience: issuer.Audience()},
		Grants:   grants,
		Log:      log,
	}, nil
}

func serveHTTP(ctx context.Context, addr string, st *stack.Stack, tokenExchange http.Handler, log *slog.Logger) error {
	mux := http.NewServeMux()
	mux.Handle("/mcp", st.Gateway.HTTPHandler(st.Issuer))
	if tokenExchange != nil {
		mux.Handle("/token", tokenExchange)
	}
	mux.HandleFunc("GET /healthz", httpx.Healthz)

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	log.Info("serving MCP over streamable HTTP", "addr", addr, "path", "/mcp")
	return serveUntilDone(ctx, ln, mux)
}

// serveInBackground binds addr before returning, so a busy port fails
// startup instead of surfacing later, then serves h until ctx ends.
func serveInBackground(ctx context.Context, name, addr string, h http.Handler, log *slog.Logger) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	go func() {
		if err := serveUntilDone(ctx, ln, h); err != nil {
			log.Error(name+" stopped", "error", err)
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

// addToolClass adds a NAME=CLASS flag to classes.
func addToolClass(classes map[string]policy.Class, v string) error {
	i := strings.LastIndex(v, "=")
	if i < 0 {
		return errors.New("want NAME=CLASS, e.g. search=read")
	}
	name, class := v[:i], policy.Class(v[i+1:])
	if _, ok := classes[name]; ok {
		return fmt.Errorf("tool %s has a class already", name)
	}
	if err := policy.CheckToolClasses(map[string]policy.Class{name: class}); err != nil {
		return err
	}
	classes[name] = class
	return nil
}
