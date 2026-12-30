package node

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestTokenAuthAndChain(t *testing.T) {
	auth := ChainAuth{
		TokenAuth{Token: "secret-123", AllowLoopback: true},
	}

	// Loopback allowed.
	req := httptest.NewRequest(http.MethodPost, "/exec", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	id, err := auth.Authenticate(req)
	if err != nil || id.Source != "loopback" {
		t.Fatalf("loopback auth = (%+v, %v)", id, err)
	}

	// Remote without token rejected.
	req = httptest.NewRequest(http.MethodPost, "/exec", nil)
	req.RemoteAddr = "203.0.113.10:54321"
	if _, err := auth.Authenticate(req); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("remote no-token err = %v, want ErrUnauthorized", err)
	}

	// Remote with valid token accepted.
	req.Header.Set("Authorization", "Bearer secret-123")
	id, err = auth.Authenticate(req)
	if err != nil || id.Source != "token" {
		t.Fatalf("remote token auth = (%+v, %v)", id, err)
	}
}

func TestConfinePath(t *testing.T) {
	root := t.TempDir()
	got, err := ConfinePath(root, "sub/file.txt")
	if err != nil {
		t.Fatalf("ConfinePath valid: %v", err)
	}
	want := filepath.Join(root, "sub", "file.txt")
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}

	if _, err := ConfinePath(root, "../escape.txt"); !errors.Is(err, ErrPathEscape) {
		t.Fatalf("escape err = %v, want ErrPathEscape", err)
	}
}

func TestBoundedBuffer(t *testing.T) {
	b := NewBoundedBuffer(10)
	_, _ = b.Write([]byte("12345"))
	if b.Truncated() || b.String() != "12345" {
		t.Fatalf("got (%q, %v)", b.String(), b.Truncated())
	}
	_, _ = b.Write([]byte("67890abcdef"))
	if !b.Truncated() {
		t.Fatal("expected Truncated() == true")
	}
	if got := b.String(); got != "7890abcdef" || len(got) != 10 {
		t.Fatalf("got %q (len %d), want 7890abcdef", got, len(got))
	}
	// Single write larger than cap.
	_, _ = b.Write([]byte(strings.Repeat("x", 50) + "END"))
	if got := b.String(); got != "xxxxxxxEND" {
		t.Fatalf("large write got %q", got)
	}
}
