// Package policies embeds Writ's default Rego rules so the Kubernetes
// controller can build bundles without reading the repository at runtime.
// The settings (writ/data.json) are embedded too, as the defaults the
// controller replaces with a WritPolicy's spec.
package policies

import (
	"embed"
	"io/fs"
	"testing/fstest"
)

// FS holds writ/*.rego, writ/data.json, and system/**.
//
//go:embed writ/*.rego writ/data.json system
var FS embed.FS

const dataPath = "writ/data.json"

// WithData returns FS with other settings in place of writ/data.json.
func WithData(data []byte) (fs.FS, error) {
	out := fstest.MapFS{dataPath: &fstest.MapFile{Data: data}}
	err := fs.WalkDir(FS, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path == dataPath {
			return err
		}
		b, err := FS.ReadFile(path)
		out[path] = &fstest.MapFile{Data: b}
		return err
	})
	return out, err
}
