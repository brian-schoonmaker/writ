// Package controller runs Writ on Kubernetes. It reconciles two custom
// resources (api/v1alpha1):
//
//   - WritPolicy: combined with Writ's embedded Rego into an OPA bundle the
//     controller serves to every gateway, exactly as the development bundle
//     server does with policies/ (same OPA config, different URL).
//   - MCPUpstream: a gateway Deployment and Service per upstream.
package controller

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"sync"
	"testing/fstest"

	v1 "github.com/brian-schoonmaker/writ/api/v1alpha1"
	"github.com/brian-schoonmaker/writ/internal/policy"
	"github.com/brian-schoonmaker/writ/policies"
)

// PolicyData converts a WritPolicy spec to Writ's policy data (the shape of
// policies/writ/data.json).
func PolicyData(spec v1.WritPolicySpec) map[string]any {
	mode := spec.DefaultMode
	if mode == "" {
		mode = "readwrite"
	}
	upstreams := map[string]any{}
	for name, u := range spec.Upstreams {
		m := map[string]any{}
		if u.Mode != "" {
			m["mode"] = u.Mode
		}
		if len(u.Environments) > 0 {
			m["environments"] = u.Environments
		}
		if len(u.ProtectedEnvironments) > 0 {
			m["protected_environments"] = u.ProtectedEnvironments
		}
		if u.ProtectedAction != "" {
			m["protected_action"] = u.ProtectedAction
		}
		if u.ApprovalTimeoutSeconds != nil {
			m["approval_timeout_seconds"] = *u.ApprovalTimeoutSeconds
		}
		upstreams[name] = m
	}
	approvers := map[string][]string{}
	for k, v := range spec.Approvers {
		approvers[k] = v
	}
	return map[string]any{
		"allow_anonymous": spec.AllowAnonymous,
		"default_mode":    mode,
		"upstreams":       upstreams,
		"approvers":       approvers,
	}
}

// BuildBundle builds the OPA bundle for spec from the embedded Rego.
func BuildBundle(spec v1.WritPolicySpec) (tarball []byte, revision string, err error) {
	data, err := json.MarshalIndent(PolicyData(spec), "", "  ")
	if err != nil {
		return nil, "", err
	}
	overlay := fstest.MapFS{"writ/data.json": &fstest.MapFile{Data: data}}
	err = fs.WalkDir(policies.FS, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path == "writ/data.json" {
			return err
		}
		b, err := fs.ReadFile(policies.FS, path)
		if err != nil {
			return err
		}
		overlay[path] = &fstest.MapFile{Data: b}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	return policy.BuildBundleFS(overlay)
}

// BundleStore holds the bundle gateways are served and serves it like a
// production bundle service: GET /bundle.tar.gz with an ETag, 304 when
// unchanged, 503 until the first bundle is set.
type BundleStore struct {
	mu       sync.RWMutex
	tarball  []byte
	revision string
}

// Set replaces the served bundle.
func (s *BundleStore) Set(tarball []byte, revision string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tarball, s.revision = tarball, revision
}

// Revision is the served bundle's revision ("" before the first Set).
func (s *BundleStore) Revision() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.revision
}

// ServeHTTP implements http.Handler.
func (s *BundleStore) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/bundle.tar.gz" {
		http.NotFound(w, r)
		return
	}
	s.mu.RLock()
	tarball, rev := s.tarball, s.revision
	s.mu.RUnlock()
	if tarball == nil {
		http.Error(w, "no policy bundle yet", http.StatusServiceUnavailable)
		return
	}
	etag := `"` + rev + `"`
	w.Header().Set("ETag", etag)
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/gzip")
	_, _ = w.Write(tarball)
}
