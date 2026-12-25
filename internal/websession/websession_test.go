package websession

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

func manager(scheme string) *Manager {
	return &Manager{BaseURL: &url.URL{Scheme: scheme, Host: "writ.example"}, Cookie: "s", Key: []byte("0123456789abcdef0123456789abcdef")}
}

func with(name, value string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: name, Value: value})
	return r
}

func TestSessionCookies(t *testing.T) {
	m := manager("https")
	good := Session{Email: "bob@example.com", Expires: time.Now().Add(time.Hour).Unix()}
	if s, ok := m.Current(with("s", m.sign("s", good))); !ok || s.Email != good.Email {
		t.Fatalf("valid session refused: %+v", s)
	}
	expired := good
	expired.Expires = time.Now().Add(-time.Minute).Unix()
	other := manager("https")
	other.Key = []byte("another key, another key, another")
	for name, cookie := range map[string]string{
		"expired":               m.sign("s", expired),
		"signed by another key": other.sign("s", good),
		"signed as a sign-in":   m.sign("s_login", good),
		"no signature":          "e30",
		"empty":                 "",
		"no email":              m.sign("s", Session{Expires: good.Expires}),
	} {
		if s, ok := m.Current(with("s", cookie)); ok {
			t.Errorf("%s: accepted as %+v", name, s)
		}
	}
}

func TestCookieAttributes(t *testing.T) {
	for scheme, secure := range map[string]bool{"https": true, "http": false} {
		w := httptest.NewRecorder()
		manager(scheme).setCookie(w, "s", "v", time.Hour)
		c := w.Result().Cookies()[0]
		if c.Secure != secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode {
			t.Errorf("%s: %+v", scheme, c)
		}
	}
}

func TestSafeNext(t *testing.T) {
	for next, want := range map[string]string{
		"/r/apr-1?x=1": "/r/apr-1?x=1", "": "/", "//evil.example": "/", "https://evil.example": "/",
		`/\evil.example`: "/", "/\t/evil.example": "/", "/a\r\nSet-Cookie: x": "/",
	} {
		if got := SafeNext(next); got != want {
			t.Errorf("SafeNext(%q) = %q, want %q", next, got, want)
		}
	}
}
