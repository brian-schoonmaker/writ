package policy

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
)

// NewOPAFromFS builds the policies in fsys into a bundle and starts embedded
// OPA on it, for callers without a bundle service: the scenario lab and
// tests. It returns the bundle's revision.
func NewOPAFromFS(ctx context.Context, fsys fs.FS, id string) (*OPA, string, error) {
	tarball, revision, err := BuildBundleFS(fsys)
	if err != nil {
		return nil, "", err
	}
	o, err := newOPAFromBundle(ctx, tarball, id)
	return o, revision, err
}

// NewOPAFromDir is NewOPAFromFS for a policy directory and, if settings isn't
// empty, a file of settings merged over its own (see BuildBundle).
func NewOPAFromDir(ctx context.Context, dir, settings, id string) (*OPA, string, error) {
	tarball, revision, err := BuildBundle(dir, settings)
	if err != nil {
		return nil, "", err
	}
	o, err := newOPAFromBundle(ctx, tarball, id)
	return o, revision, err
}

func newOPAFromBundle(ctx context.Context, tarball []byte, id string) (*OPA, error) {
	// OPA loads bundles by URL, so it needs a file; Close deletes it.
	dir, err := os.MkdirTemp("", "writ-policy-")
	if err != nil {
		return nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	path := filepath.Join(dir, "bundle.tar.gz")
	if err := os.WriteFile(path, tarball, 0o600); err != nil {
		cleanup()
		return nil, err
	}
	o, err := NewOPA(ctx, []byte("bundles:\n  writ:\n    resource: file://"+path+"\n"), id)
	if err != nil {
		cleanup()
		return nil, err
	}
	o.cleanup = cleanup
	return o, nil
}
