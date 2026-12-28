package session

import "strings"

// outputHas reports whether out contains want, ignoring differences in
// whitespace and case: agents write "ok example.com/x" for Go's
// "ok  \texample.com/x", and an exact match failed criteria that had passed.
func outputHas(out, want string) bool {
	if strings.Contains(out, want) {
		return true
	}
	squash := func(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }
	return strings.Contains(squash(out), squash(want))
}
