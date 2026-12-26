// Command writ-dev runs development stand-ins for external services, so the
// approver experience works offline. NOT for production.
//
//	writ-dev idp   -listen :8796 -issuer http://localhost:8796 -client-id writ -client-secret-env WRIT_DEV_OIDC_SECRET \
//	               -redirect http://localhost:8795/callback -users alice@example.com,bob@example.com
//	writ-dev inbox -listen :8797
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/brian-schoonmaker/writ/internal/devidp"
	"github.com/brian-schoonmaker/writ/internal/webui"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: writ-dev idp|inbox [flags]  (development only)")
		os.Exit(2)
	}
	var h http.Handler
	fs := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	listen := fs.String("listen", "", "listen address")
	switch os.Args[1] {
	case "idp":
		issuer := fs.String("issuer", "http://localhost:8796", "issuer URL as browsers see it")
		clientID := fs.String("client-id", "writ", "OAuth client ID")
		secretEnv := fs.String("client-secret-env", "WRIT_DEV_OIDC_SECRET", "environment variable holding the client secret")
		redirects := fs.String("redirect", "http://localhost:8795/callback", "comma-separated allowed redirect URIs")
		users := fs.String("users", "alice@example.com,bob@example.com,mallory@example.net", "comma-separated users who can sign in")
		_ = fs.Parse(os.Args[2:])
		secret := os.Getenv(*secretEnv)
		if secret == "" {
			fmt.Fprintf(os.Stderr, "writ-dev idp: %s is not set\n", *secretEnv)
			os.Exit(1)
		}
		if *listen == "" {
			*listen = "127.0.0.1:8796"
		}
		h = &devidp.Provider{Issuer: *issuer, ClientID: *clientID, ClientSecret: secret,
			RedirectURIs: strings.Split(*redirects, ","), Users: strings.Split(*users, ",")}
		fmt.Fprintf(os.Stderr, "writ-dev idp (DEVELOPMENT ONLY) issuer %s on %s\n", *issuer, *listen)
	case "inbox":
		var sites webui.Sites
		fs.Var(&sites, "site-link", webui.SitesUsage)
		_ = fs.Parse(os.Args[2:])
		if *listen == "" {
			*listen = "127.0.0.1:8797"
		}
		h = &devidp.Inbox{Sites: sites}
		fmt.Fprintf(os.Stderr, "writ-dev inbox (DEVELOPMENT ONLY) on %s\n", *listen)
	default:
		fmt.Fprintf(os.Stderr, "writ-dev: unknown command %q\n", os.Args[1])
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	hs := &http.Server{Addr: *listen, Handler: h, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = hs.Shutdown(shutdownCtx)
	}()
	if err := hs.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintln(os.Stderr, "writ-dev:", err)
		os.Exit(1)
	}
}
