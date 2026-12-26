package policy

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/open-policy-agent/opa/v1/ast"
	"github.com/open-policy-agent/opa/v1/bundle"
)

// BundleRoots are the data paths Writ's bundles own.
var BundleRoots = []string{"writ", "system"}

// BuildBundle packages a policy directory (Rego files and data.json) as an
// OPA bundle tarball. Test files are left out. The bundle is compiled first,
// so a broken policy is rejected here rather than in every gateway. The
// revision is a hash of the contents.
//
// settings, if not empty, names a JSON file merged over writ/data.json (see
// MergeSettings), so a deployment can differ from the directory's defaults
// without a copy of them.
func BuildBundle(dir, settings string) (tarball []byte, revision string, err error) {
	var over map[string]any
	if settings != "" {
		b, err := os.ReadFile(settings) //nolint:gosec // the operator's own file
		if err != nil {
			return nil, "", fmt.Errorf("policy settings: %w", err)
		}
		if err := json.Unmarshal(b, &over); err != nil {
			return nil, "", fmt.Errorf("policy settings in %s: %w", settings, err)
		}
	}
	dir = filepath.Clean(dir) // a "//" in the path would leak into data paths
	tarball, revision, err = buildBundle(os.DirFS(dir), over)
	if err != nil {
		return nil, "", fmt.Errorf("policies in %s: %w", dir, err)
	}
	return tarball, revision, nil
}

// BuildBundleFS is BuildBundle for any file system, e.g. embedded policies
// with generated data (the Kubernetes controller).
func BuildBundleFS(fsys fs.FS) (tarball []byte, revision string, err error) {
	return buildBundle(fsys, nil)
}

func buildBundle(fsys fs.FS, settings map[string]any) (tarball []byte, revision string, err error) {
	loader, err := bundle.NewFSLoader(fsys)
	if err != nil {
		return nil, "", err
	}
	loader = loader.WithFilter(func(_ string, info fs.FileInfo, _ int) bool {
		name := info.Name()
		return !info.IsDir() && (strings.HasSuffix(name, "_test.rego") || strings.HasSuffix(name, ".go"))
	})
	b, err := bundle.NewCustomReader(loader).Read()
	if err != nil {
		return nil, "", fmt.Errorf("read policies: %w", err)
	}
	if len(settings) > 0 {
		b.Data = MergeSettings(b.Data, map[string]any{"writ": settings})
	}

	modules := make(map[string]*ast.Module, len(b.Modules))
	for _, m := range b.Modules {
		modules[m.Path] = m.Parsed
	}
	c := ast.NewCompiler()
	if c.Compile(modules); c.Failed() {
		return nil, "", fmt.Errorf("compile policies: %w", c.Errors)
	}

	roots := BundleRoots
	b.Manifest.Roots = &roots
	content, err := writeBundle(b)
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(content)
	b.Manifest.Revision = hex.EncodeToString(sum[:])[:12]
	tarball, err = writeBundle(b)
	return tarball, b.Manifest.Revision, err
}

// MergeSettings returns base with over merged in: objects merge key by key,
// anything else (including arrays) replaces. A null removes the key.
func MergeSettings(base, over map[string]any) map[string]any {
	out := make(map[string]any, len(base))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range over {
		if v == nil {
			delete(out, k)
			continue
		}
		if ov, ok := v.(map[string]any); ok {
			if bv, ok := out[k].(map[string]any); ok {
				out[k] = MergeSettings(bv, ov)
				continue
			}
		}
		out[k] = v
	}
	return out
}

func writeBundle(b bundle.Bundle) ([]byte, error) {
	var buf bytes.Buffer
	if err := bundle.NewWriter(&buf).Write(b); err != nil {
		return nil, fmt.Errorf("write bundle: %w", err)
	}
	return buf.Bytes(), nil
}

// BundleServer serves a policy directory as an OPA bundle, rebuilt on every
// request so edits take effect at the gateways' next poll. It answers ETag /
// If-None-Match the way production bundle services (S3, nginx, OCI) do.
//
// If the directory stops compiling, it keeps serving the last good bundle and
// reports the error at /status; gateways keep enforcing the old policy.
type BundleServer struct {
	Dir string
	// Settings optionally names a JSON file merged over the directory's
	// data.json.
	Settings string

	mu       sync.Mutex
	tarball  []byte
	revision string
	lastErr  error
}

// ServeHTTP serves /bundle.tar.gz and /status.
func (s *BundleServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/bundle.tar.gz":
		s.serveBundle(w, r)
	case "/status":
		s.serveStatus(w)
	default:
		http.NotFound(w, r)
	}
}

func (s *BundleServer) refresh() {
	tarball, rev, err := BuildBundle(s.Dir, s.Settings)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastErr = err
	if err == nil {
		s.tarball, s.revision = tarball, rev
	}
}

func (s *BundleServer) serveBundle(w http.ResponseWriter, r *http.Request) {
	s.refresh()
	s.mu.Lock()
	tarball, rev := s.tarball, s.revision
	s.mu.Unlock()
	if tarball == nil {
		http.Error(w, "no valid policy bundle yet; see /status", http.StatusServiceUnavailable)
		return
	}
	ServeBundle(w, r, tarball, rev)
}

// ServeBundle answers a bundle request the way production bundle services
// do: with an ETag, and 304 when the client already has this revision.
func ServeBundle(w http.ResponseWriter, r *http.Request, tarball []byte, revision string) {
	etag := `"` + revision + `"`
	w.Header().Set("ETag", etag)
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/gzip")
	_, _ = w.Write(tarball)
}

func (s *BundleServer) serveStatus(w http.ResponseWriter) {
	s.refresh()
	s.mu.Lock()
	defer s.mu.Unlock()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if s.lastErr != nil {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = fmt.Fprintf(w, "error: %v\nserving last good revision: %s\n", s.lastErr, orNone(s.revision))
		return
	}
	_, _ = fmt.Fprintf(w, "ok\nrevision: %s\n", s.revision)
}

func orNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}
