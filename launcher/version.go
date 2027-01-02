package launcher

import (
	"regexp"
	"strconv"
)

var (
	releaseVersion = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(-[^+]+)?`)
	released       = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)
)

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
