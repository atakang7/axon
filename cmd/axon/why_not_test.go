package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// The phone never shows an address, a code or a server's own text.
func TestWhyNotIsPlain(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{&httpStatusErr{code: 401, body: `{"error":"No auth"}`}, "axon setup on your computer"},
		{fmt.Errorf("turn: %w", &httpStatusErr{code: 402}), "credit has run out"},
		{&httpStatusErr{code: 429, after: 61 * time.Minute}, "in 61 minutes"},
		{&httpStatusErr{code: 429, after: time.Second}, "slow down"},
		{&httpStatusErr{code: 503, body: "<html>"}, "can't reach my model"},
		{errors.New("dial tcp 1.2.3.4:443"), "can't reach my model"},
	} {
		got := whyNot(c.err)
		if !strings.Contains(got, c.want) || strings.ContainsAny(got, "{<") || strings.Contains(got, "tcp") {
			t.Errorf("%v is told as %q", c.err, got)
		}
	}
}
