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

	"github.com/brian-schoonmaker/writ/internal/gateway"
	"github.com/brian-schoonmaker/writ/internal/lab"
	"github.com/brian-schoonmaker/writ/internal/labapi"
)

const labUsage = `usage: writ lab [flags]

Serve the scenario lab on localhost: an API (/api/v1, described at
/api/v1/openapi.yaml) to create, validate, and run setups and scenarios in
sandboxed gateways. The files live in -dir; the web console arrives in
slice 18.

  writ lab                          # http://localhost:8799, workspace ./scenarios
  writ lab -dir ~/my-scenarios      # another workspace

`

func labCmd(args []string) error {
	fs := flag.NewFlagSet("lab", flag.ExitOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, labUsage); fs.PrintDefaults() }
	listen := fs.String("listen", "127.0.0.1:8799", "address to serve on (loopback only, until the lab has sign-in)")
	dir := fs.String("dir", "scenarios", "workspace: scenario files, with setups in setups/")
	_ = fs.Parse(args)

	host, _, err := net.SplitHostPort(*listen)
	if err != nil {
		return fmt.Errorf("-listen: %w", err)
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return errors.New("-listen: the lab can create tokens, approve calls, and write files, and has no sign-in yet; it serves loopback addresses only (e.g. 127.0.0.1:8799)")
	}
	abs, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	if info, err := os.Stat(abs); err != nil || !info.IsDir() {
		return fmt.Errorf("-dir %s: not a directory (create it, or point at the repository's scenarios/)", abs)
	}

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	spans := lab.NewSpanRecorder(500)
	spans.Install()
	api := &labapi.Server{WS: &lab.Workspace{Dir: abs}, Spans: spans, Log: log, Version: gateway.Version}

	mux := http.NewServeMux()
	mux.Handle("/api/", api.Handler())
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, labPlaceholder)
	})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	log.Info("scenario lab", "url", "http://"+ln.Addr().String(), "api", "http://"+ln.Addr().String()+"/api/v1/openapi.yaml", "workspace", abs)
	return serveUntilDone(ctx, ln, mux)
}

const labPlaceholder = `<!doctype html>
<meta charset="utf-8"><title>Writ lab</title>
<style>body{font:16px/1.5 system-ui,sans-serif;max-width:40rem;margin:3rem auto;padding:0 1rem}code{background:#f3f3f3;padding:0 .2em}</style>
<h1>Writ scenario lab</h1>
<p>The lab API is running. The web console arrives in the next slice.</p>
<ul>
<li><a href="/api/v1/openapi.yaml">API description (OpenAPI)</a></li>
<li><a href="/api/v1/scenarios">Scenarios</a> · <a href="/api/v1/setups">Setups</a> · <a href="/api/v1/runs">Runs</a></li>
</ul>
<p>Run a scenario: <code>curl -s -X POST localhost:8799/api/v1/runs -H 'Content-Type: application/json' -d '{"scenario":"sso-approval"}'</code></p>
`
