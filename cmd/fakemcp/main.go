// Command fakemcp runs the fake upstream MCP server over stdio (default) or
// streamable HTTP.
//
//	fakemcp                 # stdio, for MCP clients that spawn a process
//	fakemcp -http :8090     # streamable HTTP at http://localhost:8090/mcp
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/fakeupstream"
)

func main() {
	httpAddr := flag.String("http", "", "serve streamable HTTP on this address (e.g. :8090) instead of stdio")
	flag.Parse()

	// stdout carries the MCP protocol in stdio mode, so logs go to stderr.
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// One store shared by every session, so state persists across HTTP clients.
	store := fakeupstream.NewStore()

	if err := run(ctx, *httpAddr, store, log); err != nil {
		log.Error("fakemcp exited", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, httpAddr string, store *fakeupstream.Store, log *slog.Logger) error {
	if httpAddr == "" {
		log.Info("serving MCP over stdio")
		return fakeupstream.NewServer(store).Run(ctx, &mcp.StdioTransport{})
	}

	srv := fakeupstream.NewServer(store)
	mux := http.NewServeMux()
	// JSONResponse returns plain application/json instead of an SSE stream, so
	// responses are readable with curl.
	mux.Handle("/mcp", mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{JSONResponse: true},
	))

	hs := &http.Server{Addr: httpAddr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		// ctx is already canceled here; give in-flight requests a grace period.
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = hs.Shutdown(shutdownCtx)
	}()

	log.Info("serving MCP over streamable HTTP", "url", "http://localhost"+httpAddr+"/mcp")
	if err := hs.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
