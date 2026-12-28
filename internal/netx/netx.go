// Package netx provides a single, injectable HTTP transport boundary with
// optional offline enforcement. Every network-capable component in axon
// constructs its *http.Client through this package so callers and tests can
// inject custom RoundTrippers (mTLS, corporate proxies, offline fakes) without
// mutating process-wide globals.
package netx

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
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

// Machines reaches the user's other computers. One that loses power or falls
// asleep says no goodbye. The system asks a silent connection whether anybody
// is there, which wakes no program, so it is known within half a minute.
var Machines http.RoundTripper = func() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	dial := (&net.Dialer{Timeout: 30 * time.Second, KeepAliveConfig: net.KeepAliveConfig{
		Enable: true, Idle: 15 * time.Second, Interval: 5 * time.Second, Count: 3,
	}}).DialContext
	t.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		for {
			c, err := dial(ctx, network, addr)
			if !comesBack.wait(ctx, addr, err) {
				return c, err
			}
		}
	}
	return t
}()

// backWithin is how long a program that starts again may take.
var backWithin = 8 * time.Second

var comesBack = restarts{gone: map[string]time.Time{}}

// restarts are the addresses of programs that come right back when they end,
// as after an update, and since when they are gone.
type restarts struct {
	sync.Mutex
	gone map[string]time.Time
}

// ComesBack says that who listens at addr is started again when it ends:
// Machines then waits for it a moment instead of failing. Nothing was sent yet,
// so nothing is done twice. One that stays away is waited for only once.
func ComesBack(addr string) {
	comesBack.Lock()
	defer comesBack.Unlock()
	comesBack.gone[addr] = time.Time{}
}

// wait tells whether to try once more, after a pause.
func (r *restarts) wait(ctx context.Context, addr string, err error) bool {
	r.Lock()
	since, ok := r.gone[addr]
	if ok && err == nil {
		r.gone[addr] = time.Time{}
	} else if ok && since.IsZero() {
		since = time.Now()
		r.gone[addr] = since
	}
	r.Unlock()
	if !ok || err == nil || time.Since(since) > backWithin {
		return false
	}
	select {
	case <-ctx.Done():
		return false
	case <-time.After(100 * time.Millisecond):
		return true
	}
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

// longestLine is far more than any message holds. It only stops a program gone
// mad from filling the memory.
const longestLine = 256 << 20

// Lines reads the messages another program sends, one on each line. A message
// with a picture in it is one very long line, and a reader that gives up on it
// hears nothing after it either.
func Lines(r io.Reader) *bufio.Scanner {
	s := bufio.NewScanner(r)
	s.Buffer(nil, longestLine)
	return s
}
