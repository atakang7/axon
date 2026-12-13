package main

import (
	"regexp"
	"runtime/debug"
	"strconv"
)

var releaseVersion = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(-[^+]+)?`)

// olderThan reports whether version cur comes before release rel. A build of an
// untagged commit is stamped v2.17.19-0.<date>-<commit>: newer than v2.17.18,
// older than v2.17.19. So it moves to the next release and never back to the
// last one. A version that cannot be read ("dev") counts as older.
func olderThan(cur, rel string) bool {
	c, r := releaseVersion.FindStringSubmatch(cur), releaseVersion.FindStringSubmatch(rel)
	if c == nil || r == nil {
		return normalizeVersion(cur) != normalizeVersion(rel)
	}
	for i := 1; i <= 3; i++ {
		a, _ := strconv.Atoi(c[i])
		b, _ := strconv.Atoi(r[i])
		if a != b {
			return a < b
		}
	}
	return c[4] != "" && r[4] == ""
}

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
