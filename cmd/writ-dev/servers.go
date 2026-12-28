package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/devidp"
	"github.com/brian-schoonmaker/writ/internal/fakeupstream"
	"github.com/brian-schoonmaker/writ/internal/rendersim"
	"github.com/brian-schoonmaker/writ/internal/webui"
)

func fakeCmd(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("fake", flag.ExitOnError)
	listen := fs.String("listen", "", "serve MCP over HTTP on this address, at /mcp; empty means stdio")
	_ = fs.Parse(args)

	// One server for every session, so changes last across HTTP clients.
	srv := fakeupstream.NewServer(fakeupstream.NewStore())
	if *listen == "" {
		err := srv.Run(ctx, &mcp.StdioTransport{})
		if ctx.Err() != nil {
			return nil //nolint:nilerr // stopped, as asked
		}
		return err
	}
	mux := http.NewServeMux()
	// Plain JSON instead of an event stream, so curl shows readable answers.
	mux.Handle("/mcp", mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{JSONResponse: true},
	))
	return serve(ctx, "fake", *listen, mux)
}

func renderCmd(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("render", flag.ExitOnError)
	listen := fs.String("listen", "127.0.0.1:8091", "listen address; MCP is at /mcp")
	keyEnv := fs.String("api-key-env", "RENDERSIM_API_KEY", "environment variable holding the API key clients must present")
	_ = fs.Parse(args)
	key, err := fromEnv(*keyEnv)
	if err != nil {
		return err
	}
	srv, err := rendersim.New().Server()
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp", rendersim.Handler(srv, key))
	return serve(ctx, "render", *listen, mux)
}

func idpCmd(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("idp", flag.ExitOnError)
	listen := fs.String("listen", "127.0.0.1:8796", "listen address")
	issuer := fs.String("issuer", "http://localhost:8796", "issuer URL as browsers see it")
	clientID := fs.String("client-id", "writ", "OAuth client ID")
	secretEnv := fs.String("client-secret-env", "WRIT_DEV_OIDC_SECRET", "environment variable holding the client secret")
	redirects := fs.String("redirect", "http://localhost:8795/callback", "comma-separated allowed redirect URIs")
	users := fs.String("users", "alice@example.com,bob@example.com,mallory@example.net", "comma-separated users who can sign in")
	_ = fs.Parse(args)
	secret, err := fromEnv(*secretEnv)
	if err != nil {
		return err
	}
	return serve(ctx, "idp", *listen, &devidp.Provider{Issuer: *issuer, ClientID: *clientID, ClientSecret: secret,
		RedirectURIs: strings.Split(*redirects, ","), Users: strings.Split(*users, ",")})
}

func inboxCmd(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("inbox", flag.ExitOnError)
	listen := fs.String("listen", "127.0.0.1:8797", "listen address")
	var sites webui.Sites
	fs.Var(&sites, "site-link", webui.SitesUsage)
	_ = fs.Parse(args)
	return serve(ctx, "inbox", *listen, &devidp.Inbox{Sites: sites})
}

func fromEnv(name string) (string, error) {
	v := os.Getenv(name)
	if v == "" {
		return "", fmt.Errorf("%s is not set", name)
	}
	return v, nil
}

// serve answers with h until ctx is done, then lets open requests finish.
func serve(ctx context.Context, name, addr string, h http.Handler) error {
	hs := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		grace, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = hs.Shutdown(grace)
	}()
	fmt.Fprintf(os.Stderr, "writ-dev %s (DEVELOPMENT ONLY) on %s\n", name, addr)
	if err := hs.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
