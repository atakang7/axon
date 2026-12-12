package main

import "runtime/debug"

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
