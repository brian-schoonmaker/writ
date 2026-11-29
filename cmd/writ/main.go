// Command writ is the Writ gateway and its operator CLI.
//
//	writ serve -upstream-url http://localhost:8090/mcp -listen :8790
//	writ serve -upstream-cmd ./bin/fakemcp            # stdio, for local MCP clients
//	RENDER_API_KEY=rnd_... writ serve -upstream-preset render -listen :8792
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
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/approval"
	"github.com/brian-schoonmaker/writ/internal/audit"
	"github.com/brian-schoonmaker/writ/internal/exchange"
	"github.com/brian-schoonmaker/writ/internal/gateway"
	"github.com/brian-schoonmaker/writ/internal/identity"
	"github.com/brian-schoonmaker/writ/internal/k8sapi"
	"github.com/brian-schoonmaker/writ/internal/k8sauth"
	"github.com/brian-schoonmaker/writ/internal/policy"
	"github.com/brian-schoonmaker/writ/internal/render"
	"github.com/brian-schoonmaker/writ/internal/upstream"
)

const usage = `usage: writ <command> [flags]

commands:
  serve    run the gateway in front of one upstream MCP server
  audit    inspect the audit log (writ audit tail)
  policy     test, build, serve, and evaluate policy bundles
  token      issue, list, and revoke agent tokens
  approvals  list calls waiting for approval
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
	readyTimeout := fs.Duration("ready-timeout", 60*time.Second, "how long to wait for the upstream at startup")
	auditDB := fs.String("audit-db", "", "record every tool call in this SQLite file (empty disables auditing)")
	adminListen := fs.String("admin-listen", "", "serve the admin API (/audit/events, /healthz) on this address, e.g. 127.0.0.1:9790")
	identityDir := fs.String("identity-dir", "", "issue and verify agent tokens; keeps signing.key and tokens.db here (empty: tokens are rejected)")
	k8sExchange := fs.String("k8s-token-exchange", "", "serve RFC 8693 token exchange at /token for the Kubernetes ServiceAccounts in this grants file (in a pod; needs -identity-dir)")
	approvalTimeout := fs.Duration("approval-timeout", 2*time.Minute, "how long a call waits for approval when the policy doesn't say")
	approvalMax := fs.Duration("approval-max-timeout", time.Hour, "longest any call may wait for approval")
	policyConfig := fs.String("policy-config", "", "OPA configuration file naming the policy bundle (empty disables policy); ${VAR} is expanded from the environment")
	verbose := fs.Bool("v", false, "log every forwarded call")
	_ = fs.Parse(args)

	level := slog.LevelInfo
	if *verbose {
		level = slog.LevelDebug
	}
	// stdout carries the MCP protocol in stdio mode, so logs go to stderr.
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))

	up, err := newUpstream(upstreamFlags{
		name: *upName, preset: *upPreset, url: *upURL, cmd: *upCmd, tokenEnv: *upTokenEnv,
	})
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	gw := gateway.New(up, log)
	defer func() { _ = gw.Close() }()
	if *upPreset == "render" {
		gw.SetProfile(render.Profile())
		gw.SetResolver(render.NewResolver(30 * time.Second))
	}

	var auditLog audit.Log
	if *auditDB != "" {
		db, err := audit.Open(*auditDB)
		if err != nil {
			return err
		}
		defer func() { _ = db.Close() }()
		auditLog = db
		gw.EnableAudit(db)
		log.Info("audit log enabled", "path", *auditDB)
	} else {
		log.Warn("audit log disabled; pass -audit-db to record tool calls")
	}

	var issuer *identity.Issuer
	if *identityDir != "" {
		issuer, err = identity.Open(filepath.Join(*identityDir, "signing.key"), filepath.Join(*identityDir, "tokens.db"), "writ:"+up.Name())
		if err != nil {
			return err
		}
		defer func() { _ = issuer.Close() }()
		log.Info("agent tokens enabled", "audience", issuer.Audience())
	}

	// Approvals are resolved through the admin API; without it, calls that
	// need approval are denied.
	var approvals *approval.Store
	if *adminListen != "" {
		approvals = approval.NewStore()
		gw.EnableApprovals(approvals, *approvalTimeout, *approvalMax)
		if err := startAdmin(ctx, *adminListen, auditLog, approvals, issuer, log); err != nil {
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
	} else {
		log.Warn("policy disabled; pass -policy-config to enforce policy")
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
}

func newUpstream(f upstreamFlags) (upstream.Upstream, error) {
	if f.url != "" && f.cmd != "" {
		return nil, errors.New("use either -upstream-url or -upstream-cmd, not both")
	}

	var up upstream.Upstream
	switch f.preset {
	case "render":
		if f.cmd != "" {
			return nil, errors.New("-upstream-preset render uses HTTP; drop -upstream-cmd")
		}
		r := render.NewUpstream(render.Options{Endpoint: f.url, TokenEnv: f.tokenEnv})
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
			h := &upstream.HTTP{ID: name, Endpoint: f.url}
			if f.tokenEnv != "" {
				h.Credentials = upstream.EnvToken{Var: f.tokenEnv}
			}
			up = h
		case f.cmd != "":
			if f.tokenEnv != "" {
				return nil, errors.New("-upstream-token-env needs an HTTP upstream (-upstream-url)")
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

// startAdmin serves the admin API in the background. It binds synchronously
// so a busy port fails startup instead of surfacing later.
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

func startAdmin(ctx context.Context, addr string, l audit.Log, approvals *approval.Store, issuer *identity.Issuer, log *slog.Logger) error {
	mux := http.NewServeMux()
	approval.Register(mux, approvals)
	if issuer != nil {
		issuer.Register(mux)
	}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintln(w, "ok")
	})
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
