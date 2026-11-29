package rendersim

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/brian-schoonmaker/writ/internal/upstream"
)

// STS is the simulator's offline stand-in for a token service that mints
// short-lived upstream credentials (Render itself only issues long-lived API
// keys from its Dashboard). Clients authenticate with HTTP Basic client
// credentials:
//
//	POST /oauth/token   grant_type=client_credentials → {"access_token", "token_type", "expires_in"}
//	POST /oauth/revoke  revoke every key issued so far (simulates an incident)
//	GET  /oauth/keys    fingerprints and status of issued keys (never the keys)
type STS struct {
	ClientID     string
	ClientSecret string
	TTL          time.Duration
	Now          func() time.Time

	mu   sync.Mutex
	keys map[string]stsKey
}

type stsKey struct {
	issued, expires time.Time
	revoked         bool
}

func (s *STS) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Valid reports whether key was issued here and is neither expired nor
// revoked.
func (s *STS) Valid(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	k, ok := s.keys[key]
	return ok && !k.revoked && s.now().Before(k.expires)
}

func (s *STS) authorized(r *http.Request) bool {
	id, secret, ok := r.BasicAuth()
	return ok && subtle.ConstantTimeCompare([]byte(id), []byte(s.ClientID)) == 1 &&
		subtle.ConstantTimeCompare([]byte(secret), []byte(s.ClientSecret)) == 1
}

// ServeHTTP implements http.Handler.
func (s *STS) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.authorized(r) {
		w.Header().Set("WWW-Authenticate", `Basic realm="render-simulator-sts"`)
		writeJSONStatus(w, http.StatusUnauthorized, map[string]string{"error": "invalid_client"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.keys == nil {
		s.keys = map[string]stsKey{}
	}
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/oauth/token":
		if r.PostFormValue("grant_type") != "client_credentials" {
			writeJSONStatus(w, http.StatusBadRequest, map[string]string{"error": "unsupported_grant_type"})
			return
		}
		b := make([]byte, 24)
		_, _ = rand.Read(b)
		key := "rnd_sts_" + base64.RawURLEncoding.EncodeToString(b)
		now := s.now()
		s.keys[key] = stsKey{issued: now, expires: now.Add(s.TTL)}
		writeJSONStatus(w, http.StatusOK, map[string]any{"access_token": key, "token_type": "Bearer", "expires_in": int(s.TTL.Seconds())})
	case r.Method == http.MethodPost && r.URL.Path == "/oauth/revoke":
		n := 0
		for k, v := range s.keys {
			if !v.revoked {
				v.revoked = true
				s.keys[k] = v
				n++
			}
		}
		writeJSONStatus(w, http.StatusOK, map[string]int{"revoked": n})
	case r.Method == http.MethodGet && r.URL.Path == "/oauth/keys":
		type view struct {
			Fingerprint string    `json:"fingerprint"`
			Issued      time.Time `json:"issued"`
			Expires     time.Time `json:"expires"`
			Status      string    `json:"status"`
		}
		out := []view{}
		now := s.now()
		for k, v := range s.keys {
			st := "valid"
			switch {
			case v.revoked:
				st = "revoked"
			case !now.Before(v.expires):
				st = "expired"
			}
			out = append(out, view{upstream.Fingerprint(k), v.issued, v.expires, st})
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Issued.Before(out[j].Issued) })
		writeJSONStatus(w, http.StatusOK, map[string]any{"keys": out})
	default:
		http.NotFound(w, r)
	}
}

func writeJSONStatus(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
