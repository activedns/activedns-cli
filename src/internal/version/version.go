// Package version holds build information, set at link time:
//
//	go build -ldflags "-X github.com/activedns/activedns-cli/internal/version.Version=1.2.3"
package version

var (
	// Version is the release version, without the leading "v".
	Version = "dev"
	// Commit is the git commit the binary was built from.
	Commit = "none"
	// Date is the build time, RFC 3339.
	Date = "unknown"
)
