// Command rendersim runs the offline Render MCP simulator over streamable HTTP.
//
//	RENDERSIM_API_KEY=rnd_sim_demo rendersim -http :8091
//
// Clients must send "Authorization: Bearer $RENDERSIM_API_KEY".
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

	"github.com/brian-schoonmaker/writ/internal/rendersim"
)

func main() {
	addr := flag.String("http", ":8091", "listen address")
	keyEnv := flag.String("api-key-env", "RENDERSIM_API_KEY", "environment variable holding the API key clients must present")
	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	key := os.Getenv(*keyEnv)
	if key == "" {
		log.Error("API key not set", "env", *keyEnv)
		os.Exit(1)
	}

	srv, err := rendersim.New().Server()
	if err != nil {
		log.Error("load catalog", "error", err)
		os.Exit(1)
	}

	mux := http.NewServeMux()
	mux.Handle("/mcp", rendersim.Handler(srv, key))
	hs := &http.Server{Addr: *addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		// ctx is already canceled here; give in-flight requests a grace period.
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = hs.Shutdown(shutdownCtx)
	}()

	log.Info("serving simulated Render MCP", "addr", *addr, "path", "/mcp")
	if err := hs.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("rendersim exited", "error", err)
		os.Exit(1)
	}
}
