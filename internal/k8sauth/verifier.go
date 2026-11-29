// Package k8sauth verifies Kubernetes ServiceAccount tokens the way
// workload-identity federation does: against the cluster's OIDC discovery
// document and signing keys, with the audience pinned. It needs no extra RBAC
// (service account issuer discovery is open to all ServiceAccounts by
// default) and works for projected tokens and `kubectl create token`.
package k8sauth

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/brian-schoonmaker/writ/internal/k8sapi"
)

// Subject is the workload a verified token belongs to.
type Subject struct {
	Namespace      string
	ServiceAccount string
	Pod            string // empty for tokens not bound to a pod
	Expires        time.Time
}

// Verifier checks ServiceAccount tokens issued by one cluster.
type Verifier struct {
	API *k8sapi.Client
	// Audience the token must be issued for, e.g. "writ:render". Tokens for
	// the API server itself are rejected, so a pod's default token can't be
	// replayed here.
	Audience string

	mu      sync.Mutex
	issuer  string
	keys    map[string]*rsa.PublicKey
	fetched time.Time
	now     func() time.Time
}

type k8sClaims struct {
	jwt.RegisteredClaims
	Kubernetes struct {
		Namespace      string `json:"namespace"`
		ServiceAccount struct {
			Name string `json:"name"`
		} `json:"serviceaccount"`
		Pod *struct {
			Name string `json:"name"`
		} `json:"pod,omitempty"`
	} `json:"kubernetes.io"`
}

// ErrNotServiceAccount means the token isn't a ServiceAccount token.
var ErrNotServiceAccount = errors.New("not a Kubernetes service account token")

// Verify checks signature (RS256), issuer, audience, and lifetime, and
// returns the workload.
func (v *Verifier) Verify(ctx context.Context, raw string) (Subject, error) {
	if err := v.load(ctx, false); err != nil {
		return Subject{}, err
	}
	var c k8sClaims
	_, err := jwt.ParseWithClaims(raw, &c, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		key, err := v.key(ctx, kid)
		if err != nil {
			return nil, err
		}
		return key, nil
	},
		jwt.WithValidMethods([]string{"RS256"}),
		jwt.WithIssuer(v.issuerName()),
		jwt.WithAudience(v.Audience),
		jwt.WithExpirationRequired(),
		jwt.WithTimeFunc(v.clock),
		jwt.WithLeeway(5*time.Second))
	if err != nil {
		return Subject{}, err
	}
	if c.Kubernetes.Namespace == "" || c.Kubernetes.ServiceAccount.Name == "" {
		return Subject{}, ErrNotServiceAccount
	}
	s := Subject{Namespace: c.Kubernetes.Namespace, ServiceAccount: c.Kubernetes.ServiceAccount.Name, Expires: c.ExpiresAt.Time}
	if c.Kubernetes.Pod != nil {
		s.Pod = c.Kubernetes.Pod.Name
	}
	return s, nil
}

func (v *Verifier) clock() time.Time {
	if v.now != nil {
		return v.now()
	}
	return time.Now()
}

func (v *Verifier) issuerName() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.issuer
}

// key returns the signing key for kid, refreshing the key set once if kid is
// unknown (the API server rotated keys).
func (v *Verifier) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	v.mu.Lock()
	k := v.keys[kid]
	v.mu.Unlock()
	if k != nil {
		return k, nil
	}
	if err := v.load(ctx, true); err != nil {
		return nil, err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if k := v.keys[kid]; k != nil {
		return k, nil
	}
	return nil, fmt.Errorf("unknown signing key %q", kid)
}

// load fetches discovery and the key set: on first use, when forced (at most
// every 30s), and every 10 minutes.
func (v *Verifier) load(ctx context.Context, force bool) error {
	v.mu.Lock()
	age := v.clock().Sub(v.fetched)
	fresh := v.keys != nil && (age < 10*time.Minute) && (!force || age < 30*time.Second)
	v.mu.Unlock()
	if fresh {
		return nil
	}

	var disc struct {
		Issuer string `json:"issuer"`
	}
	if err := v.API.Do(ctx, "GET", "/.well-known/openid-configuration", "", nil, &disc); err != nil {
		return fmt.Errorf("service account issuer discovery: %w", err)
	}
	// Fetch keys from the API server we already trust (the discovery
	// document's jwks_uri may name a node address).
	var set struct {
		Keys []struct {
			Kid string `json:"kid"`
			Kty string `json:"kty"`
			Alg string `json:"alg"`
			Use string `json:"use"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := v.API.Do(ctx, "GET", "/openid/v1/jwks", "", nil, &set); err != nil {
		return fmt.Errorf("service account signing keys: %w", err)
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
		return errors.New("service account signing keys: no usable RSA keys")
	}
	v.mu.Lock()
	v.issuer, v.keys, v.fetched = disc.Issuer, keys, v.clock()
	v.mu.Unlock()
	return nil
}
