// Package policies embeds Writ's default Rego rules so the Kubernetes
// controller can build bundles without reading the repository at runtime.
// The settings (writ/data.json) are embedded too, as the defaults the
// controller replaces with a WritPolicy's spec.
package policies

import "embed"

// FS holds writ/*.rego, writ/data.json, and system/**.
//
//go:embed writ/*.rego writ/data.json system
var FS embed.FS
