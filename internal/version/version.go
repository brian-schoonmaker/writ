// Package version is which Writ this is.
package version

import (
	"runtime/debug"
	"strings"
)

// release is set when a release is built (scripts/dist.sh, Dockerfile):
// -ldflags "-X github.com/brian-schoonmaker/writ/internal/version.release=0.1.0"
var release string

// String is the release, such as "0.1.0". Other builds have what Go knows
// about the commit they came from, or "dev".
func String() string {
	if release != "" {
		return release
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return strings.TrimPrefix(info.Main.Version, "v")
	}
	return "dev"
}
