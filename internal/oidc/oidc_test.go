package oidc_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/brian-schoonmaker/writ/internal/oidc"
)

// Some providers' issuers end in a slash (Auth0's do) and some don't, and
// operators may leave it off or add one. The token has to say exactly what the
// provider's discovery document does.
func TestIssuerWithAndWithoutASlash(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	for _, slash := range []string{"", "/"} {
		mux := http.NewServeMux()
		ts := httptest.NewServer(mux)
		t.Cleanup(ts.Close)
		issuer := ts.URL + slash
		reply := func(path string, v any) {
			mux.HandleFunc("GET "+path, func(w http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(w).Encode(v) })
		}
		reply("/.well-known/openid-configuration", map[string]string{"issuer": issuer, "authorization_endpoint": ts.URL + "/authorize",
			"token_endpoint": ts.URL + "/token", "jwks_uri": ts.URL + "/jwks"})
		reply("/jwks", map[string]any{"keys": []map[string]string{{"kid": "k", "kty": "RSA",
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes())}}})
		token := func(iss string) string {
			tok := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{"iss": iss, "aud": "writ", "nonce": "n",
				"exp": time.Now().Add(time.Minute).Unix(), "email": "bob@example.com", "email_verified": true})
			tok.Header["kid"] = "k"
			s, err := tok.SignedString(key)
			if err != nil {
				t.Fatal(err)
			}
			return s
		}

		for _, configured := range []string{ts.URL, ts.URL + "/"} {
			p := &oidc.Provider{Issuer: configured, ClientID: "writ"}
			if c, err := p.Verify(context.Background(), token(issuer), "n"); err != nil || c.Email != "bob@example.com" {
				t.Errorf("issuer %s, configured %s: %+v, %v", issuer, configured, c, err)
			}
			other := strings.TrimSuffix(issuer, "/")
			if slash == "" {
				other += "/"
			}
			for _, iss := range []string{other, "https://other.example.com", ""} {
				if _, err := p.Verify(context.Background(), token(iss), "n"); err == nil || !strings.Contains(err.Error(), "issuer") {
					t.Errorf("issuer %s accepted a token from %q: %v", issuer, iss, err)
				}
			}
		}
	}
}
