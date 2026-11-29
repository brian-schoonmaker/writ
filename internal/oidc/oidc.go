// Package oidc signs approvers in with OpenID Connect (authorization code
// flow with PKCE) and verifies their ID tokens. It works with any standard
// provider (Google, Okta, Entra ID, Dex) and with writ-dev's offline
// provider.
package oidc

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/oauth2"
)

// Provider is one OIDC issuer and this app's client registration.
type Provider struct {
	Issuer       string // as the browser sees it; must match the ID token's iss
	ClientID     string
	ClientSecret string
	RedirectURL  string
	// Backchannel, if set, replaces the Issuer prefix for server-to-server
	// calls (discovery, token, keys), e.g. when the gateway reaches the
	// provider by a different hostname than browsers do (Docker).
	Backchannel string
	HTTP        *http.Client

	mu        sync.Mutex
	authURL   string
	tokenURL  string
	jwksURL   string
	keys      map[string]*rsa.PublicKey
	fetchedAt time.Time
}

// Claims are the ID token claims Writ uses.
type Claims struct {
	jwt.RegisteredClaims
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	Name          string `json:"name"`
	Nonce         string `json:"nonce"`
}

func (p *Provider) client() *http.Client {
	if p.HTTP != nil {
		return p.HTTP
	}
	return &http.Client{Timeout: 10 * time.Second}
}

// back rewrites a browser-facing provider URL for server-to-server use.
func (p *Provider) back(u string) string {
	if p.Backchannel == "" {
		return u
	}
	return strings.Replace(u, strings.TrimRight(p.Issuer, "/"), strings.TrimRight(p.Backchannel, "/"), 1)
}

func (p *Provider) getJSON(ctx context.Context, url string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := p.client().Do(req) //nolint:gosec // operator-configured identity provider
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// Discover loads the provider's endpoints and keys. It is called lazily and
// again when an unknown signing key appears.
func (p *Provider) Discover(ctx context.Context) error {
	var d struct {
		Issuer        string `json:"issuer"`
		Authorization string `json:"authorization_endpoint"`
		Token         string `json:"token_endpoint"`
		JWKS          string `json:"jwks_uri"`
	}
	if err := p.getJSON(ctx, p.back(strings.TrimRight(p.Issuer, "/")+"/.well-known/openid-configuration"), &d); err != nil {
		return fmt.Errorf("oidc discovery: %w", err)
	}
	if strings.TrimRight(d.Issuer, "/") != strings.TrimRight(p.Issuer, "/") {
		return fmt.Errorf("oidc discovery: issuer %q doesn't match configured %q", d.Issuer, p.Issuer)
	}
	var set struct {
		Keys []struct {
			Kid, Kty, Use, N, E string
		} `json:"keys"`
	}
	if err := p.getJSON(ctx, p.back(d.JWKS), &set); err != nil {
		return fmt.Errorf("oidc keys: %w", err)
	}
	keys := map[string]*rsa.PublicKey{}
	for _, k := range set.Keys {
		if k.Kty != "RSA" || (k.Use != "" && k.Use != "sig") {
			continue
		}
		n, err1 := base64.RawURLEncoding.DecodeString(k.N)
		e, err2 := base64.RawURLEncoding.DecodeString(k.E)
		if err1 != nil || err2 != nil || len(e) == 0 || len(e) > 4 {
			continue
		}
		keys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	}
	if len(keys) == 0 {
		return errors.New("oidc keys: no usable RSA keys")
	}
	p.mu.Lock()
	p.authURL, p.tokenURL, p.jwksURL, p.keys, p.fetchedAt = d.Authorization, d.Token, d.JWKS, keys, time.Now()
	p.mu.Unlock()
	return nil
}

func (p *Provider) config() *oauth2.Config {
	p.mu.Lock()
	defer p.mu.Unlock()
	return &oauth2.Config{
		ClientID: p.ClientID, ClientSecret: p.ClientSecret, RedirectURL: p.RedirectURL,
		Endpoint: oauth2.Endpoint{AuthURL: p.authURL, TokenURL: p.back(p.tokenURL), AuthStyle: oauth2.AuthStyleInParams},
		Scopes:   []string{"openid", "email", "profile"},
	}
}

// AuthCodeURL starts a login: the browser goes here. state, nonce, and the
// PKCE verifier must be kept (in a signed cookie) for Exchange.
func (p *Provider) AuthCodeURL(ctx context.Context, state, nonce, verifier string) (string, error) {
	p.mu.Lock()
	ready := p.authURL != ""
	p.mu.Unlock()
	if !ready {
		if err := p.Discover(ctx); err != nil {
			return "", err
		}
	}
	return p.config().AuthCodeURL(state, oauth2.S256ChallengeOption(verifier), oauth2.SetAuthURLParam("nonce", nonce)), nil
}

// Exchange trades the authorization code for tokens and verifies the ID
// token (signature, issuer, audience, expiry, nonce, verified email).
func (p *Provider) Exchange(ctx context.Context, code, nonce, verifier string) (Claims, error) {
	ctx = context.WithValue(ctx, oauth2.HTTPClient, p.client())
	tok, err := p.config().Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return Claims{}, fmt.Errorf("oidc token exchange: %w", err)
	}
	raw, _ := tok.Extra("id_token").(string)
	if raw == "" {
		return Claims{}, errors.New("oidc: no id_token in the token response")
	}
	return p.Verify(ctx, raw, nonce)
}

// Verify checks an ID token.
func (p *Provider) Verify(ctx context.Context, raw, nonce string) (Claims, error) {
	var c Claims
	_, err := jwt.ParseWithClaims(raw, &c, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		p.mu.Lock()
		k := p.keys[kid]
		stale := time.Since(p.fetchedAt) > 30*time.Second
		p.mu.Unlock()
		if k == nil && stale {
			if err := p.Discover(ctx); err != nil {
				return nil, err
			}
			p.mu.Lock()
			k = p.keys[kid]
			p.mu.Unlock()
		}
		if k == nil {
			return nil, fmt.Errorf("unknown signing key %q", kid)
		}
		return k, nil
	},
		jwt.WithValidMethods([]string{"RS256"}),
		jwt.WithIssuer(strings.TrimRight(p.Issuer, "/")),
		jwt.WithAudience(p.ClientID),
		jwt.WithExpirationRequired(),
		jwt.WithLeeway(30*time.Second))
	if err != nil {
		return Claims{}, fmt.Errorf("oidc: invalid id_token: %w", err)
	}
	if c.Nonce != nonce {
		return Claims{}, errors.New("oidc: id_token nonce doesn't match this login")
	}
	if c.Email == "" || !c.EmailVerified {
		return Claims{}, errors.New("oidc: the account has no verified email")
	}
	return c, nil
}
