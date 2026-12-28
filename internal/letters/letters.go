// Package letters reads what the user typed whatever keyboard they typed it on,
// and shortens text without breaking a letter.
package letters

import "strings"

// Lower is what the user typed in small letters, with one i for all four of
// them. A Turkish keyboard makes "DO İT" of "do it", and an English one "HAYIR"
// of "hayır". What it is compared with has to be written with that i.
func Lower(s string) string { return strings.ToLower(oneI.Replace(s)) }

var oneI = strings.NewReplacer("İ", "i", "I", "i", "ı", "i", "i\u0307", "i")

// Short is s with at most max letters, and a "…" where the rest was.
func Short(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= max {
		return string(r)
	}
	return string(r[:max]) + "…"
}

// Line is s on one line, with at most max letters.
func Line(s string, max int) string { return Short(strings.Join(strings.Fields(s), " "), max) }
