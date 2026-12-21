// Package netx provides a single, injectable HTTP transport boundary with
// optional offline enforcement. Every network-capable component in axon
// constructs its *http.Client through this package so callers and tests can
// inject custom RoundTrippers (mTLS, corporate proxies, offline fakes) without
// mutating process-wide globals.
package netx

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"
)

// ErrOffline is returned when an outbound request is blocked by Offline mode.
var ErrOffline = errors.New("netx: outbound network disabled (offline mode)")

// Options configures an HTTP client created by NewClient.
type Options struct {
	// Timeout bounds a single HTTP request. Zero means no client-level timeout.
	Timeout time.Duration

	// Transport overrides http.DefaultTransport when non-nil.
	Transport http.RoundTripper

	// Offline rejects outbound HTTP requests with ErrOffline.
	Offline bool

	// AllowLoopback permits requests to localhost / 127.0.0.1 / ::1 even when
	// Offline is true (useful for local models, local daemons, and httptest).
	AllowLoopback bool
}

// NewClient constructs an *http.Client honoring Transport, Timeout, and Offline.
func NewClient(opts Options) *http.Client {
	rt := opts.Transport
	if rt == nil {
		rt = http.DefaultTransport
	}
	if opts.Offline {
		rt = &offlineTransport{
			base:          rt,
			allowLoopback: opts.AllowLoopback,
		}
	}
	return &http.Client{
		Timeout:   opts.Timeout,
		Transport: rt,
	}
}

type offlineTransport struct {
	base          http.RoundTripper
	allowLoopback bool
}

func (t *offlineTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req != nil && req.URL != nil && t.allowLoopback && IsLoopbackHost(req.URL.Hostname()) {
		return t.base.RoundTrip(req)
	}
	host := ""
	if req != nil && req.URL != nil {
		host = req.URL.Host
	}
	return nil, fmt.Errorf("%w: %s", ErrOffline, host)
}

// IsLoopbackHost reports whether host refers to the local loopback interface.
func IsLoopbackHost(host string) bool {
	h := strings.TrimSpace(strings.ToLower(host))
	if h == "" {
		return false
	}
	if h == "localhost" {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback()
	}
	return false
}
