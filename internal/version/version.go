// Package version holds the CLI/daemon version. It can be overridden with
// -ldflags "-X github.com/bykenx/antigravity-proxy-macos/internal/version.Version=...".
package version

var (
	// Version is the release version of the macOS implementation.
	Version = "0.1.0"
	// Commit is filled at build time when available.
	Commit = "dev"
)

// String returns a display-friendly version string.
func String() string {
	if Commit == "" || Commit == "dev" {
		return Version
	}
	return Version + " (" + Commit + ")"
}
