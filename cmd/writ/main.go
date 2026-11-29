// Command writ is the Writ gateway and its operator CLI.
//
//	writ serve -upstream-url http://localhost:8090/mcp -listen :8790
//	writ serve -upstream-cmd ./bin/fakemcp            # stdio, for local MCP clients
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
	upName := fs.String("upstream-name", "upstream", "name for the upstream in logs and errors")
	readyTimeout := fs.Duration("ready-timeout", 60*time.Second, "how long to wait for the upstream at startup")
	verbose := fs.Bool("v", false, "log every forwarded call")
	_ = fs.Parse(args)

	level := slog.LevelInfo
	if *verbose {
		level = slog.LevelDebug
	}
	// stdout carries the MCP protocol in stdio mode, so logs go to stderr.
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))

	up, err := newUpstream(*upName, *upURL, *upCmd)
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

func newUpstream(name, url, cmd string) (upstream.Upstream, error) {
	switch {
	case url != "" && cmd != "":
		return nil, errors.New("use either -upstream-url or -upstream-cmd, not both")
	case url != "":
		return &upstream.HTTP{ID: name, Endpoint: url}, nil
	case cmd != "":
		return upstream.NewCommand(name, cmd)
	default:
		return nil, errors.New("one of -upstream-url or -upstream-cmd is required")
	}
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
