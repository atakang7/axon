// Package node defines the execution-node primitive shared by local machines
// and remote compute daemons (axon-node). Tools operate against a Node without
// caring whether it is local or remote, and network/mesh plugins (such as
// plug/tailscale) plug in via Authenticator and Discovery.
package node

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ErrUnauthorized is returned when no Authenticator accepts a request.
var ErrUnauthorized = errors.New("node: unauthorized peer")

// ErrPathEscape is returned when a requested path escapes its confined root.
var ErrPathEscape = errors.New("node: path escapes workspace root")

// Info describes a compute node's identity and capabilities.
type Info struct {
	Name   string   `json:"name"`
	OS     string   `json:"os"`
	Arch   string   `json:"arch"`
	Has    []string `json:"has,omitempty"`
	Folder string   `json:"folder,omitempty"`
	Addr   string   `json:"addr,omitempty"`
}

// ExecRequest describes one command to execute on a Node.
type ExecRequest struct {
	Command   string
	Dir       string
	Workspace string
	Timeout   time.Duration
}

// ExecResult is the outcome of one Node.Exec call.
type ExecResult struct {
	Output    string
	ExitCode  int
	Truncated bool
}

// Node is the unified execution primitive for local and remote machines.
type Node interface {
	Info(ctx context.Context) (Info, error)
	Exec(ctx context.Context, req ExecRequest) (ExecResult, error)
	ReadFile(ctx context.Context, path string) ([]byte, error)
	WriteFile(ctx context.Context, path string, data []byte) error
}

// PeerIdentity identifies an authenticated remote caller.
type PeerIdentity struct {
	Subject string
	Source  string // e.g. "loopback", "token", "tailscale"
	Addr    string
}

// Authenticator verifies whether an inbound HTTP request to a Node is allowed.
type Authenticator interface {
	Authenticate(r *http.Request) (PeerIdentity, error)
}

// Discovery returns candidate host:port addresses for remote Nodes.
type Discovery interface {
	Peers(ctx context.Context) ([]string, error)
}

// Network is a private line between the user's own computers.
type Network interface {
	Authenticator
	Discovery
	// Has reports whether an address belongs to it.
	Has(ip net.IP) bool
	// Own is what the user has on it. Being on it is not enough: a machine of
	// someone else can be too.
	Own(ctx context.Context) (Own, error)
	// Secure gives what listens on a port of this computer an https address
	// for the user's devices. Browsers let a page call the user only from one.
	Secure(ctx context.Context, port string) (string, error)
}

// Own is the user's part of a Network. Next is set even with an error.
type Own struct {
	Name    string   // what the user knows it as
	Get     string   // where another device gets it
	Ready   bool     // this computer is on it
	IPs     []string // this computer's addresses on it
	Devices []Device
	Next    string // what the user does next to have another computer on it
	Page    string // where they do that, if there is a page
	Host    string // this computer's name for https addresses, once those are on
	TurnOn  string // what the user does to turn them on
	On      string // where
}

// Device is another device of the same user.
type Device struct {
	Name   string
	Phone  bool
	Online bool
	IPs    []string
}

// TokenAuth authenticates loopback callers and callers presenting a matching
// Bearer token.
type TokenAuth struct {
	Token         string
	AllowLoopback bool
}

func (a TokenAuth) Authenticate(r *http.Request) (PeerIdentity, error) {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	if a.AllowLoopback {
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			return PeerIdentity{Subject: "localhost", Source: "loopback", Addr: host}, nil
		}
	}
	if a.Token != "" {
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if subtle.ConstantTimeCompare([]byte(got), []byte(a.Token)) == 1 {
			return PeerIdentity{Subject: "bearer", Source: "token", Addr: host}, nil
		}
	}
	return PeerIdentity{}, ErrUnauthorized
}

// ChainAuth succeeds if any child Authenticator accepts the request.
type ChainAuth []Authenticator

func (c ChainAuth) Authenticate(r *http.Request) (PeerIdentity, error) {
	for _, a := range c {
		if a == nil {
			continue
		}
		if id, err := a.Authenticate(r); err == nil {
			return id, nil
		}
	}
	return PeerIdentity{}, ErrUnauthorized
}

// StaticDiscovery returns a fixed list of peer addresses.
type StaticDiscovery struct {
	Addrs []string
}

func (d StaticDiscovery) Peers(context.Context) ([]string, error) {
	out := make([]string, len(d.Addrs))
	copy(out, d.Addrs)
	return out, nil
}

// ConfinePath resolves target under root and rejects any path traversal that
// escapes root.
func ConfinePath(root, target string) (string, error) {
	if strings.TrimSpace(root) == "" {
		return "", fmt.Errorf("%w: empty root", ErrPathEscape)
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	joined := target
	if !filepath.IsAbs(joined) {
		joined = filepath.Join(absRoot, joined)
	}
	absTarget, err := filepath.Abs(joined)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(absRoot, absTarget)
	if err != nil {
		return "", err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %q outside %q", ErrPathEscape, target, absRoot)
	}
	return absTarget, nil
}

// BoundedBuffer is a thread-safe tail buffer that retains at most capBytes of
// the most recent bytes written, preventing unbounded RAM growth from noisy
// subprocesses.
type BoundedBuffer struct {
	mu        sync.Mutex
	capBytes  int
	buf       []byte
	truncated bool
}

// NewBoundedBuffer creates a BoundedBuffer retaining the last capBytes bytes.
func NewBoundedBuffer(capBytes int) *BoundedBuffer {
	if capBytes <= 0 {
		capBytes = 64 << 10
	}
	return &BoundedBuffer{capBytes: capBytes}
}

// Write implements io.Writer.
func (b *BoundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	if n >= b.capBytes {
		b.buf = append(b.buf[:0], p[n-b.capBytes:]...)
		b.truncated = true
		return n, nil
	}
	if len(b.buf)+n > b.capBytes {
		drop := len(b.buf) + n - b.capBytes
		b.buf = append(b.buf[drop:], p...)
		b.truncated = true
		return n, nil
	}
	b.buf = append(b.buf, p...)
	return n, nil
}

// String returns the retained tail content.
func (b *BoundedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}

// Truncated reports whether older bytes were dropped to stay within capBytes.
func (b *BoundedBuffer) Truncated() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.truncated
}
