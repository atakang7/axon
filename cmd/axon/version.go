package main

import (
	"regexp"
	"runtime/debug"
)

var pseudoVersion = regexp.MustCompile(`[-.]\d{14}-[0-9a-f]{12}(\+|$)|\+dirty$`)

// isLocalBuild reports a binary built from a checkout rather than a release.
// Go stamps those with a version such as v2.17.17-0.20261213043352-812767a4c1de,
// and the updater used to swap them for the last release on their first start.
func isLocalBuild(v string) bool { return v == "dev" || pseudoVersion.MatchString(v) }

// A `go install …@vX` build has no ldflags, but the module version is in the
// build info; use it so records and -version name the real version.
func init() {
	if version != "dev" {
		return
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		version = bi.Main.Version
	}
}
