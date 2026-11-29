// Command rendersim runs the offline Render MCP simulator over streamable HTTP.
//
//	RENDERSIM_API_KEY=rnd_sim_demo rendersim -http :8091
//
// Clients must send "Authorization: Bearer $RENDERSIM_API_KEY".
package main

import (
	"context"
	"crypto/subtle"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/rendersim"
)

func main() {
	addr := flag.String("http", ":8091", "listen address")
	keyEnv := flag.String("api-key-env", "RENDERSIM_API_KEY", "environment variable holding the API key clients must present")
	stsSecretEnv := flag.String("sts-client-secret-env", "", "also serve a token endpoint at /oauth/token that mints short-lived keys, for clients authenticating with this environment variable's secret")
	stsClientID := flag.String("sts-client-id", "writ-gateway", "client ID for the token endpoint")
	stsTTL := flag.Duration("sts-key-ttl", 20*time.Second, "lifetime of keys from the token endpoint")
	stdio := flag.Bool("stdio", os.Getenv("RENDERSIM_STDIO") == "1", "serve MCP over stdin/stdout instead of HTTP (no API key; for a gateway that starts the simulator itself), also set by RENDERSIM_STDIO=1")
	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if *stdio {
		srv, err := rendersim.New().Server()
		if err != nil {
			log.Error("load catalog", "error", err)
			os.Exit(1)
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if err := srv.Run(ctx, &mcp.StdioTransport{}); err != nil && ctx.Err() == nil {
			log.Error("rendersim exited", "error", err)
			os.Exit(1)
		}
		return
	}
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
	static := []byte("Bearer " + key)
	var sts *rendersim.STS
	if *stsSecretEnv != "" {
		secret := os.Getenv(*stsSecretEnv)
		if secret == "" {
			log.Error("token endpoint secret not set", "env", *stsSecretEnv)
			os.Exit(1)
		}
		sts = &rendersim.STS{ClientID: *stsClientID, ClientSecret: secret, TTL: *stsTTL}
		mux.Handle("/oauth/", sts)
		log.Info("serving a token endpoint for short-lived keys", "path", "/oauth/token", "ttl", *stsTTL)
	}
	// The static key (like a Render API key) or an unexpired, unrevoked
	// key from the token endpoint.
	mux.Handle("/mcp", rendersim.HandlerWith(srv, func(h string) bool {
		if subtle.ConstantTimeCompare([]byte(h), static) == 1 {
			return true
		}
		tok, ok := strings.CutPrefix(h, "Bearer ")
		return ok && sts != nil && sts.Valid(tok)
	}))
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
