// Package httpserve runs an HTTP server until it's told to stop.
package httpserve

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"
)

// grace is how long requests get to finish.
const grace = 5 * time.Second

// UntilDone serves h on ln until ctx ends. It returns once open requests have
// finished, or after 5 seconds, so what they still have to do gets done before
// the process exits. Event streams never finish, so they end with ctx.
func UntilDone(ctx context.Context, ln net.Listener, h http.Handler) error {
	hs := &http.Server{Handler: endStreams(ctx, h), ReadHeaderTimeout: 10 * time.Second}
	failed := make(chan error, 1)
	go func() { failed <- hs.Serve(ln) }()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	// Serve returns as soon as Shutdown starts; it's Shutdown that waits.
	limit, cancel := context.WithTimeout(context.WithoutCancel(ctx), grace)
	defer cancel()
	if err := hs.Shutdown(limit); err != nil {
		_ = hs.Close()
	}
	if err := <-failed; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func endStreams(stop context.Context, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
			ctx, cancel := context.WithCancel(r.Context())
			defer cancel()
			defer context.AfterFunc(stop, cancel)()
			r = r.WithContext(ctx)
		}
		h.ServeHTTP(w, r)
	})
}
