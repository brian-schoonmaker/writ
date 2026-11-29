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
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/gateway"
	"github.com/brian-schoonmaker/writ/internal/render"
	"github.com/brian-schoonmaker/writ/internal/upstream"
)

const usage = `usage: writ <command> [flags]

commands:
  serve    run the gateway in front of one upstream MCP server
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

	readyCtx, cancel := context.WithTimeout(ctx, *readyTimeout)
	defer cancel()
	if err := gw.WaitReady(readyCtx); err != nil {
		return err
	}

	if *listen == "" {
		log.Info("serving MCP over stdio")
		return gw.Server().Run(ctx, &mcp.StdioTransport{})
	}
	return serveHTTP(ctx, *listen, gw, log)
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

func serveHTTP(ctx context.Context, addr string, gw *gateway.Gateway, log *slog.Logger) error {
	mux := http.NewServeMux()
	// JSONResponse keeps responses readable with curl (no SSE framing).
	mux.Handle("/mcp", mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return gw.Server() },
		&mcp.StreamableHTTPOptions{JSONResponse: true},
	))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintln(w, "ok")
	})

	hs := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		// ctx is already canceled here; give in-flight requests a grace period.
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = hs.Shutdown(shutdownCtx)
	}()

	log.Info("serving MCP over streamable HTTP", "addr", addr, "path", "/mcp")
	if err := hs.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
