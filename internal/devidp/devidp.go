// Package devidp is an offline OpenID Connect provider for development, CI,
// and demos. It is NOT for production: anyone who can reach it can sign in as
// any configured user by clicking their name. It is strict about the
// protocol (PKCE S256, exact redirect URIs, single-use 60s codes, client
// secret, RS256 ID tokens) so Writ's client code is exercised for real.
package devidp

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"html/template"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Provider is the dev IdP.
type Provider struct {
	Issuer       string   // e.g. http://localhost:8796
	ClientID     string   // e.g. writ
	ClientSecret string   // e.g. dev-secret
	RedirectURIs []string // exact matches
	Users        []string // emails

	once sync.Once
	key  *rsa.PrivateKey
	mu   sync.Mutex
	reqs map[string]authReq // pending logins, by id
	code map[string]authReq // issued codes
}

type authReq struct {
	clientID, redirectURI, state, nonce, challenge, user string
	expires                                              time.Time
}

func (p *Provider) init() {
	p.once.Do(func() {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic(err)
		}
		p.key = k
		p.reqs = map[string]authReq{}
		p.code = map[string]authReq{}
	})
}

func random() string {
	b := make([]byte, 18)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// ServeHTTP implements http.Handler.
func (p *Provider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.init()
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		writeJSON(w, http.StatusOK, map[string]any{
			"issuer":                                p.Issuer,
			"authorization_endpoint":                p.Issuer + "/authorize",
			"token_endpoint":                        p.Issuer + "/token",
			"jwks_uri":                              p.Issuer + "/jwks",
			"response_types_supported":              []string{"code"},
			"subject_types_supported":               []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
			"code_challenge_methods_supported":      []string{"S256"},
		})
	case "/jwks":
		writeJSON(w, http.StatusOK, map[string]any{"keys": []map[string]string{{
			"kty": "RSA", "use": "sig", "alg": "RS256", "kid": "dev-1",
			"n": base64.RawURLEncoding.EncodeToString(p.key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(p.key.E)).Bytes()),
		}}})
	case "/authorize":
		p.authorize(w, r)
	case "/authorize/as":
		p.signInAs(w, r)
	case "/token":
		p.token(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (p *Provider) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	switch {
	case q.Get("response_type") != "code":
		http.Error(w, "response_type must be code", http.StatusBadRequest)
		return
	case q.Get("client_id") != p.ClientID:
		http.Error(w, "unknown client_id", http.StatusBadRequest)
		return
	case !slices.Contains(p.RedirectURIs, q.Get("redirect_uri")):
		http.Error(w, "redirect_uri is not registered", http.StatusBadRequest)
		return
	case q.Get("code_challenge") == "" || q.Get("code_challenge_method") != "S256":
		http.Error(w, "PKCE with S256 is required", http.StatusBadRequest)
		return
	}
	id := random()
	p.mu.Lock()
	p.reqs[id] = authReq{
		clientID: p.ClientID, redirectURI: q.Get("redirect_uri"), state: q.Get("state"),
		nonce: q.Get("nonce"), challenge: q.Get("code_challenge"), expires: time.Now().Add(5 * time.Minute),
	}
	p.mu.Unlock()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	_ = loginPage.Execute(w, map[string]any{"ID": id, "Users": p.Users})
}

func (p *Provider) signInAs(w http.ResponseWriter, r *http.Request) {
	id, user := r.URL.Query().Get("req"), r.URL.Query().Get("user")
	p.mu.Lock()
	req, ok := p.reqs[id]
	delete(p.reqs, id)
	p.mu.Unlock()
	if !ok || time.Now().After(req.expires) || !slices.Contains(p.Users, user) {
		http.Error(w, "unknown or expired login, or unknown user", http.StatusBadRequest)
		return
	}
	req.user, req.expires = user, time.Now().Add(60*time.Second)
	code := random()
	p.mu.Lock()
	p.code[code] = req
	p.mu.Unlock()
	u, _ := url.Parse(req.redirectURI)
	v := u.Query()
	v.Set("code", code)
	v.Set("state", req.state)
	u.RawQuery = v.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound)
}

func (p *Provider) token(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.ParseForm() != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	f := r.PostForm
	p.mu.Lock()
	req, ok := p.code[f.Get("code")]
	delete(p.code, f.Get("code")) // single use
	p.mu.Unlock()
	sum := sha256.Sum256([]byte(f.Get("code_verifier")))
	switch {
	case f.Get("grant_type") != "authorization_code" || !ok || time.Now().After(req.expires):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
		return
	case f.Get("client_id") != p.ClientID || subtle.ConstantTimeCompare([]byte(f.Get("client_secret")), []byte(p.ClientSecret)) != 1:
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_client"})
		return
	case f.Get("redirect_uri") != req.redirectURI:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant", "error_description": "redirect_uri mismatch"})
		return
	case base64.RawURLEncoding.EncodeToString(sum[:]) != req.challenge:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant", "error_description": "PKCE verification failed"})
		return
	}
	now := time.Now()
	sub := sha256.Sum256([]byte(req.user))
	idTok := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss": p.Issuer, "aud": p.ClientID, "sub": base64.RawURLEncoding.EncodeToString(sub[:12]),
		"iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(), "nonce": req.nonce,
		"email": req.user, "email_verified": true, "name": strings.Split(req.user, "@")[0],
	})
	idTok.Header["kid"] = "dev-1"
	signed, err := idTok.SignedString(p.key)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": random(), "token_type": "Bearer", "expires_in": 300, "id_token": signed,
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

var loginPage = template.Must(template.New("login").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Writ dev sign-in</title>
<style>body{font:15px/1.5 system-ui,sans-serif;max-width:520px;margin:48px auto;padding:0 16px}
.warn{background:#fff4ce;border:1px solid #e3c35a;padding:10px 12px;border-radius:8px}
a.user{display:block;margin:8px 0;padding:10px 12px;border:1px solid #ccc;border-radius:8px;text-decoration:none;color:inherit}
@media (prefers-color-scheme: dark){body{background:#111;color:#eee}.warn{background:#3a3000;border-color:#7a6400}a.user{border-color:#444}}</style></head>
<body><h1>Writ dev sign-in</h1>
<p class="warn">Development identity provider. Not for production: anyone who can reach it can sign in as any listed user.</p>
<p>Sign in as:</p>
{{range .Users}}<a class="user" href="/authorize/as?req={{$.ID}}&amp;user={{.}}">{{.}}</a>{{end}}
</body></html>`))
