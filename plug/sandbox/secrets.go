package sandbox

import (
	"net/http"
	"strings"
)

// SecretRule binds a named secret to an outbound HTTP header for matching hosts
// so the daemon/host adds the secret on the way out without ever placing its
// value inside the sandbox room, session, or trace.
type SecretRule struct {
	Host   string // exact host or suffix starting with "."
	Header string // e.g. "Authorization"
	Prefix string // e.g. "Bearer "
	Value  string
}

// SecretTransport wraps an http.RoundTripper and injects matching SecretRules
// on outbound requests.
type SecretTransport struct {
	Base  http.RoundTripper
	Rules []SecretRule
}

func (t *SecretTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.Base
	if base == nil {
		base = http.DefaultTransport
	}
	clone := req.Clone(req.Context())
	host := strings.ToLower(clone.URL.Hostname())
	for _, r := range t.Rules {
		want := strings.ToLower(strings.TrimSpace(r.Host))
		if want == "" || r.Value == "" || r.Header == "" {
			continue
		}
		if host == want || (strings.HasPrefix(want, ".") && strings.HasSuffix(host, want)) {
			clone.Header.Set(r.Header, r.Prefix+r.Value)
		}
	}
	return base.RoundTrip(clone)
}
