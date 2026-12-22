package main

import (
	"strings"
	"testing"
)

func TestTheLoginEntryKeepsWhatWasAskedFor(t *testing.T) {
	for _, c := range []struct {
		opts envFlags
		want string
	}{
		{envFlags{name: "pc", folder: "/w", listen: "0.0.0.0:19336"}, "axon env -name pc -folder /w"},
		{envFlags{name: "pc", folder: "/w", listen: "127.0.0.1:20000", mountDir: "/m"},
			"axon env -name pc -folder /w -listen 127.0.0.1:20000 -mount-dir /m"},
	} {
		if got := strings.Join(loginCommand("axon", c.opts), " "); got != c.want {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
}
