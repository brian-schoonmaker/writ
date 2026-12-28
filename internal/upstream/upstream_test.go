package upstream_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brian-schoonmaker/writ/internal/fakeupstream"
	"github.com/brian-schoonmaker/writ/internal/upstream"
)

func TestEnvTokenMissing(t *testing.T) {
	t.Setenv("WRIT_TEST_TOKEN", "")
	_, err := upstream.EnvToken{Var: "WRIT_TEST_TOKEN"}.Token(context.Background())
	if err == nil || !strings.Contains(err.Error(), "WRIT_TEST_TOKEN is not set") {
		t.Fatalf("want a not-set error naming the variable, got %v", err)
	}
}

// fakeServer serves the fake upstream and records the Authorization header of
// every request. It answers 401 unless the header matches want (if want != "").
func fakeServer(t *testing.T, want string, seen *[]string) *httptest.Server {
	t.Helper()
	srv := fakeupstream.NewServer(fakeupstream.NewStore())
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := r.Header.Get("Authorization")
		*seen = append(*seen, got)
		if want != "" && got != want {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	return ts
}

func TestHTTPInjectsBearerToken(t *testing.T) {
	t.Setenv("WRIT_TEST_TOKEN", "s3cret")
	var seen []string
	ts := fakeServer(t, "Bearer s3cret", &seen)

	up := &upstream.HTTP{ID: "fake", Endpoint: ts.URL, Credentials: upstream.EnvToken{Var: "WRIT_TEST_TOKEN"}}
	cs, err := up.Connect(context.Background())
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = cs.Close() }()
	if _, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "list_items"}); err != nil {
		t.Fatalf("call: %v", err)
	}
	if len(seen) == 0 {
		t.Fatal("server saw no requests")
	}
	for i, h := range seen {
		if h != "Bearer s3cret" {
			t.Errorf("request %d had Authorization %q", i, h)
		}
	}
}

func TestHTTPWithoutCredentialsSendsNoAuthHeader(t *testing.T) {
	var seen []string
	ts := fakeServer(t, "", &seen)
	cs, err := (&upstream.HTTP{ID: "fake", Endpoint: ts.URL}).Connect(context.Background())
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = cs.Close() }()
	for i, h := range seen {
		if h != "" {
			t.Errorf("request %d unexpectedly had Authorization %q", i, h)
		}
	}
}

func TestHTTPRejectedCredentialsAreErrUnauthorized(t *testing.T) {
	t.Setenv("WRIT_TEST_TOKEN", "wrong")
	var seen []string
	ts := fakeServer(t, "Bearer right", &seen)

	up := &upstream.HTTP{ID: "fake", Endpoint: ts.URL, Credentials: upstream.EnvToken{Var: "WRIT_TEST_TOKEN"}}
	_, err := up.Connect(context.Background())
	if !errors.Is(err, upstream.ErrUnauthorized) {
		t.Fatalf("want ErrUnauthorized, got %v", err)
	}
	if strings.Contains(err.Error(), "wrong") {
		t.Fatalf("error leaks the token: %v", err)
	}
}

func TestRedirectsStayWithTheUpstream(t *testing.T) {
	t.Setenv("WRIT_TEST_TOKEN", "s3cret")
	var elsewhere, seen []string
	other := fakeServer(t, "", &elsewhere)
	ts := fakeServer(t, "Bearer s3cret", &seen)
	serve := ts.Config.Handler
	ts.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/moved":
			http.Redirect(w, r, "/mcp", http.StatusTemporaryRedirect)
		case "/away":
			http.Redirect(w, r, other.URL+"/mcp?key=hunter2", http.StatusTemporaryRedirect)
		default:
			serve.ServeHTTP(w, r)
		}
	})

	for name, creds := range map[string]upstream.CredentialSource{"with a credential": upstream.EnvToken{Var: "WRIT_TEST_TOKEN"}, "without": nil} {
		_, err := (&upstream.HTTP{ID: "fake", Endpoint: ts.URL + "/away", Credentials: creds}).Connect(t.Context())
		if !errors.Is(err, upstream.ErrRedirected) || upstream.Cause(err) != upstream.ErrRedirected.Error() {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(elsewhere) != 0 {
		t.Errorf("the other server got %d requests, with %q", len(elsewhere), elsewhere)
	}

	// Many servers redirect /mcp to /mcp/ or back.
	cs, err := (&upstream.HTTP{ID: "fake", Endpoint: ts.URL + "/moved", Credentials: upstream.EnvToken{Var: "WRIT_TEST_TOKEN"}}).Connect(t.Context())
	if err != nil {
		t.Fatalf("a redirect within the server: %v", err)
	}
	defer func() { _ = cs.Close() }()
	if _, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "list_items"}); err != nil {
		t.Error(err)
	}
}
