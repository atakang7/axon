package voice

import (
	"regexp"
	"strings"
)

// A cue tells the speaking voice how to sound: [softly], [short pause].
var cueRe = regexp.MustCompile(`(^|\s)\[[a-z][a-z ]{2,24}\](\(?)`)

// Written is a spoken answer as it should be read on a screen: without cues.
func Written(spoken string) string {
	out := cueRe.ReplaceAllStringFunc(spoken, func(m string) string {
		if strings.HasSuffix(m, "(") {
			return m // a link
		}
		if m[0] != '[' {
			return m[:1]
		}
		return ""
	})
	lines := strings.Split(out, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSpace(strings.ReplaceAll(l, "  ", " "))
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}
