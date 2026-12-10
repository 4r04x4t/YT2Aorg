// Package buildinfo exposes the version metadata stamped into the binary at
// build time.
package buildinfo

import "fmt"

// These values are overwritten by the linker in release builds
// (-ldflags "-X github.com/4r04x4t/YT2Aorg/internal/buildinfo.version=...").
// The defaults describe a local development build.
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

// Info describes one build of yt2aorg.
type Info struct {
	// Version is the semantic version, or "dev" for local builds.
	Version string
	// Commit is the git commit the binary was built from.
	Commit string
	// Date is the build date.
	Date string
}

// Current returns the metadata of the running binary.
func Current() Info {
	return Info{Version: version, Commit: commit, Date: date}
}

// String formats the build metadata as a single human-readable line.
func (i Info) String() string {
	return fmt.Sprintf("yt2aorg %s (commit %s, built %s)", i.Version, i.Commit, i.Date)
}
