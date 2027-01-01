// Package node defines the execution-node primitive shared by local and remote
// machines, and who may call one. Tools operate against a Node without caring
// whether it is local or remote.
package node

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"
)

// ErrUnauthorized is returned when no Authenticator accepts a request.
var ErrUnauthorized = errors.New("node: unauthorized peer")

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

// What a caller can be.
const (
	Machine = "machine"
	App     = "app"
	Agent   = "agent"
)

// PeerIdentity is who calls, as its key proved it.
type PeerIdentity struct {
	Subject string // the machine's, app's or agent's name
	Kind    string // Machine, App or Agent
	Machine string // the machine it runs on
	Local   bool   // that machine is this one
	Source  string // how it proved it: "key"
	Addr    string
}

// Authenticator verifies whether an inbound HTTP request to a Node is allowed.
type Authenticator interface {
	Authenticate(r *http.Request) (PeerIdentity, error)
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
