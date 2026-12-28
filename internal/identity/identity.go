// Package identity issues and verifies short-lived agent tokens.
//
// A token says which agent is calling, on whose behalf, for what task, and
// with which scopes. It is an Ed25519-signed JWT using RFC 8693's delegation
// shape: "sub" is the principal (usually a person) and "act.sub" is the agent
// acting for them. Each gateway signs with its own key (generated on first
// start and kept next to its audit log), records every token it issues, and
// rejects revoked ones. Tokens are only accepted by the gateway that issued
// them ("aud").
package identity

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	_ "modernc.org/sqlite" // pure-Go SQLite driver
)

// Limits on token lifetime. Short by design: agents re-issue rather than
// hold long-lived credentials.
const (
	DefaultTTL = 15 * time.Minute
	MaxTTL     = 24 * time.Hour
)

// Grant is what an operator asks for when issuing a token.
type Grant struct {
	Agent      string        `json:"agent"`
	OnBehalfOf string        `json:"onBehalfOf,omitempty"`
	Task       string        `json:"task,omitempty"`
	Scopes     []string      `json:"scopes"`
	TTL        time.Duration `json:"-"`
	IssuedBy   string        `json:"issuedBy,omitempty"`
}

// Record is an issued token, as stored (never the token itself).
type Record struct {
	ID         string     `json:"id"`
	Agent      string     `json:"agent"`
	OnBehalfOf string     `json:"onBehalfOf,omitempty"`
	Task       string     `json:"task,omitempty"`
	Scopes     []string   `json:"scopes"`
	Issued     time.Time  `json:"issued"`
	Expires    time.Time  `json:"expires"`
	IssuedBy   string     `json:"issuedBy,omitempty"`
	Revoked    *time.Time `json:"revoked,omitempty"`
}

// Identity is a verified caller, as policies and the audit log see it.
type Identity struct {
	Agent      string   `json:"id"`
	OnBehalfOf string   `json:"on_behalf_of,omitempty"`
	Task       string   `json:"task,omitempty"`
	TokenID    string   `json:"token_id"`
	Scopes     []string `json:"scopes"`
}

type claims struct {
	jwt.RegisteredClaims
	Act   *actor `json:"act,omitempty"`
	Task  string `json:"task,omitempty"`
	Scope string `json:"scope,omitempty"`
}

type actor struct {
	Sub string `json:"sub"`
}

// Errors.
var (
	ErrRevoked     = errors.New("token has been revoked")
	ErrExpired     = errors.New("token has expired")
	ErrUnknown     = errors.New("token was not issued by this gateway")
	ErrNotFound    = errors.New("token not found")
	ErrInvalidName = errors.New("agent and on-behalf-of names must be 1-64 characters of letters, digits, . _ @ -")
)

var nameRE = regexp.MustCompile(`^[A-Za-z0-9._@-]{1,64}$`)
var scopeRE = regexp.MustCompile(`^(\*|[a-z0-9_-]+:(\*|read|write|destructive|unknown))$`)

// Issuer signs and verifies tokens for one gateway.
type Issuer struct {
	audience string
	key      ed25519.PrivateKey
	db       *sql.DB
	now      func() time.Time

	mu      sync.RWMutex
	revoked map[string]bool
}

// Open loads (or creates) the signing key at keyPath and the token database
// at dbPath. audience names the gateway, e.g. "writ:render".
func Open(keyPath, dbPath, audience string) (*Issuer, error) {
	key, err := LoadOrCreateKey(keyPath)
	if err != nil {
		return nil, err
	}
	if err := PrivateFile(dbPath); err != nil {
		return nil, fmt.Errorf("open token db: %w", err)
	}
	db, err := sql.Open("sqlite", "file:"+dbPath+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, fmt.Errorf("open token db: %w", err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS tokens (
		id TEXT PRIMARY KEY, agent TEXT NOT NULL, on_behalf_of TEXT NOT NULL, task TEXT NOT NULL,
		scopes TEXT NOT NULL, issued TEXT NOT NULL, expires TEXT NOT NULL, issued_by TEXT NOT NULL,
		revoked TEXT NOT NULL DEFAULT '')`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("init token db %s: %w", dbPath, err)
	}
	iss := &Issuer{audience: audience, key: key, db: db, now: time.Now, revoked: map[string]bool{}}
	rows, err := db.Query(`SELECT id FROM tokens WHERE revoked != ''`)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = db.Close()
			return nil, err
		}
		iss.revoked[id] = true
	}
	return iss, rows.Err()
}

// Close closes the token database.
func (i *Issuer) Close() error { return i.db.Close() }

// Audience is the "aud" this issuer signs and accepts.
func (i *Issuer) Audience() string { return i.audience }

// PublicKey is the verification key, for JWKS.
func (i *Issuer) PublicKey() ed25519.PublicKey { return i.key.Public().(ed25519.PublicKey) }

// Validate reports every reason a token can't be issued for g.
func (g Grant) Validate() error {
	var errs []error
	if !nameRE.MatchString(g.Agent) || (g.OnBehalfOf != "" && !nameRE.MatchString(g.OnBehalfOf)) {
		errs = append(errs, ErrInvalidName)
	}
	if len(g.Scopes) == 0 {
		errs = append(errs, errors.New("at least one scope is required, e.g. render:read"))
	}
	for _, s := range g.Scopes {
		if !scopeRE.MatchString(s) {
			errs = append(errs, fmt.Errorf("invalid scope %q (want <upstream>:<read|write|destructive|*> or *)", s))
		}
	}
	if len(g.Task) > 200 {
		errs = append(errs, errors.New("task must be at most 200 characters"))
	}
	if g.TTL > MaxTTL {
		errs = append(errs, fmt.Errorf("ttl %s exceeds the maximum of %s", g.TTL, MaxTTL))
	}
	return errors.Join(errs...)
}

// Issue signs a token for g and records it.
func (i *Issuer) Issue(ctx context.Context, g Grant) (string, Record, error) {
	if err := g.Validate(); err != nil {
		return "", Record{}, err
	}
	ttl := g.TTL
	if ttl <= 0 {
		ttl = DefaultTTL
	}

	now := i.now().UTC().Truncate(time.Second)
	rec := Record{
		ID: newID(), Agent: g.Agent, OnBehalfOf: g.OnBehalfOf, Task: g.Task, Scopes: g.Scopes,
		Issued: now, Expires: now.Add(ttl), IssuedBy: g.IssuedBy,
	}
	c := claims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer: i.audience, Audience: jwt.ClaimStrings{i.audience}, ID: rec.ID,
			IssuedAt: jwt.NewNumericDate(now), NotBefore: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(rec.Expires),
		},
		Task:  g.Task,
		Scope: strings.Join(g.Scopes, " "),
	}
	// RFC 8693: sub is the principal; act.sub is the agent acting for them.
	if g.OnBehalfOf != "" {
		c.Subject, c.Act = g.OnBehalfOf, &actor{Sub: g.Agent}
	} else {
		c.Subject = g.Agent
	}
	tok, err := jwt.NewWithClaims(jwt.SigningMethodEdDSA, c).SignedString(i.key)
	if err != nil {
		return "", Record{}, err
	}
	if _, err := i.db.ExecContext(ctx,
		`INSERT INTO tokens (id, agent, on_behalf_of, task, scopes, issued, expires, issued_by) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.ID, rec.Agent, rec.OnBehalfOf, rec.Task, strings.Join(rec.Scopes, " "),
		rec.Issued.Format(time.RFC3339), rec.Expires.Format(time.RFC3339), rec.IssuedBy); err != nil {
		return "", Record{}, fmt.Errorf("record token: %w", err)
	}
	return tok, rec, nil
}

// Verify checks a token's signature, algorithm, audience, issuer, lifetime,
// and revocation, and returns who it identifies.
func (i *Issuer) Verify(tok string) (Identity, time.Time, error) {
	var c claims
	_, err := jwt.ParseWithClaims(tok, &c, func(*jwt.Token) (any, error) { return i.PublicKey(), nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodEdDSA.Alg()}),
		jwt.WithAudience(i.audience), jwt.WithIssuer(i.audience),
		jwt.WithExpirationRequired(), jwt.WithIssuedAt(), jwt.WithTimeFunc(i.now), jwt.WithLeeway(5*time.Second))
	if err != nil {
		return Identity{}, time.Time{}, err
	}
	if c.ID == "" {
		return Identity{}, time.Time{}, ErrUnknown
	}
	i.mu.RLock()
	revoked := i.revoked[c.ID]
	i.mu.RUnlock()
	if revoked {
		return Identity{}, time.Time{}, ErrRevoked
	}
	id := Identity{Agent: c.Subject, Task: c.Task, TokenID: c.ID, Scopes: strings.Fields(c.Scope)}
	if c.Act != nil {
		id.Agent, id.OnBehalfOf = c.Act.Sub, c.Subject
	}
	return id, c.ExpiresAt.Time, nil
}

// Active reports whether an issued token may still be used, by ID: nil, or
// why not. The gateway asks after a call waited for approval, since the
// token may have been revoked or have expired in the meantime.
func (i *Issuer) Active(ctx context.Context, id string) error {
	rec, err := i.Get(ctx, id)
	switch {
	case err != nil:
		return err
	case rec.Revoked != nil:
		return ErrRevoked
	case !i.now().Before(rec.Expires):
		return ErrExpired
	}
	return nil
}

// Revoke marks a token revoked; later requests with it are rejected.
func (i *Issuer) Revoke(ctx context.Context, id string) (Record, error) {
	res, err := i.db.ExecContext(ctx, `UPDATE tokens SET revoked = ? WHERE id = ? AND revoked = ''`, i.now().UTC().Format(time.RFC3339), id)
	if err != nil {
		return Record{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, err := i.Get(ctx, id); err != nil {
			return Record{}, err
		}
	}
	i.mu.Lock()
	i.revoked[id] = true
	i.mu.Unlock()
	return i.Get(ctx, id)
}

// Get returns one issued token's record.
func (i *Issuer) Get(ctx context.Context, id string) (Record, error) {
	recs, err := i.query(ctx, `WHERE id = ?`, id)
	if err != nil {
		return Record{}, err
	}
	if len(recs) == 0 {
		return Record{}, ErrNotFound
	}
	return recs[0], nil
}

// List returns issued tokens, newest first; active only unless all is set.
func (i *Issuer) List(ctx context.Context, all bool) ([]Record, error) {
	if all {
		return i.query(ctx, `ORDER BY issued DESC`)
	}
	return i.query(ctx, `WHERE revoked = '' AND expires > ? ORDER BY issued DESC`, i.now().UTC().Format(time.RFC3339))
}

func (i *Issuer) query(ctx context.Context, where string, args ...any) ([]Record, error) {
	rows, err := i.db.QueryContext(ctx, `SELECT id, agent, on_behalf_of, task, scopes, issued, expires, issued_by, revoked FROM tokens `+where, args...) //nolint:gosec // constant fragments only
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Record{}
	for rows.Next() {
		var r Record
		var scopes, issued, expires, revoked string
		if err := rows.Scan(&r.ID, &r.Agent, &r.OnBehalfOf, &r.Task, &scopes, &issued, &expires, &r.IssuedBy, &revoked); err != nil {
			return nil, err
		}
		r.Scopes = strings.Fields(scopes)
		r.Issued, _ = time.Parse(time.RFC3339, issued)
		r.Expires, _ = time.Parse(time.RFC3339, expires)
		if revoked != "" {
			t, _ := time.Parse(time.RFC3339, revoked)
			r.Revoked = &t
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// LoadOrCreateKey reads a PKCS#8 PEM Ed25519 key, creating one (0600) if
// the file doesn't exist.
func LoadOrCreateKey(path string) (ed25519.PrivateKey, error) {
	b, err := os.ReadFile(path) //nolint:gosec // operator-supplied key path
	if errors.Is(err, os.ErrNotExist) {
		_, priv, gerr := ed25519.GenerateKey(rand.Reader)
		if gerr != nil {
			return nil, gerr
		}
		der, merr := x509.MarshalPKCS8PrivateKey(priv)
		if merr != nil {
			return nil, merr
		}
		pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
		if werr := os.WriteFile(path, pemBytes, 0o600); werr != nil {
			return nil, fmt.Errorf("write signing key: %w", werr)
		}
		return priv, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read signing key: %w", err)
	}
	block, _ := pem.Decode(b)
	if block == nil {
		return nil, fmt.Errorf("signing key %s is not PEM", path)
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse signing key: %w", err)
	}
	priv, ok := k.(ed25519.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("signing key %s is not Ed25519", path)
	}
	return priv, nil
}

func newID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return "tok_" + base64.RawURLEncoding.EncodeToString(b)
}
