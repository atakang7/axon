package axon

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBrowserGuardNoteAndBlock(t *testing.T) {
	a := &Agent{}
	defer a.clearBrowserHosts()

	// Localhost / loopback are never blocked
	for _, u := range []string{"http://localhost:3000/app", "http://127.0.0.1:8080", "http://[::1]:5173"} {
		a.noteBrowserURL("mcp_new_page", json.RawMessage(`{"url":"`+u+`"}`))
	}
	if msg := a.browserShellBlock("bash", json.RawMessage(`{"command":"curl http://localhost:3000/api"}`)); msg != "" {
		t.Fatalf("localhost should not be blocked, got %q", msg)
	}

	// Non-browser tool name is ignored
	a.noteBrowserURL("read_file", json.RawMessage(`{"url":"https://example.com"}`))
	if msg := a.browserShellBlock("bash", json.RawMessage(`{"command":"curl https://example.com"}`)); msg != "" {
		t.Fatalf("non-browser tool should not register host, got %q", msg)
	}

	// Browser navigation registers host (case-insensitive)
	a.noteBrowserURL("chrome_navigate_page", json.RawMessage(`{"url":"https://Example.COM/dashboard"}`))

	for _, cmd := range []string{
		"curl -s https://example.com/api",
		"wget https://EXAMPLE.COM/index.html",
		"iwr https://example.com/data",
		"Invoke-RestMethod https://example.com/v1",
	} {
		msg := a.browserShellBlock("bash", json.RawMessage(`{"command":"`+cmd+`"}`))
		if !strings.Contains(msg, "refused:") {
			t.Errorf("expected refusal for %q, got %q", cmd, msg)
		}
	}

	// Unrelated host is allowed
	if msg := a.browserShellBlock("bash", json.RawMessage(`{"command":"curl https://other.org/ok"}`)); msg != "" {
		t.Fatalf("unrelated host should be allowed, got %q", msg)
	}

	// Non-exec tool is never blocked
	if msg := a.browserShellBlock("read_file", json.RawMessage(`{"command":"curl https://example.com"}`)); msg != "" {
		t.Fatalf("non-exec tool should not be blocked, got %q", msg)
	}

	// clearBrowserHosts removes entry from package-level map (no *Agent leak)
	a.clearBrowserHosts()
	if _, ok := browserHosts.Load(a); ok {
		t.Fatalf("browserHosts still retains *Agent after clearBrowserHosts")
	}
	if msg := a.browserShellBlock("bash", json.RawMessage(`{"command":"curl https://example.com"}`)); msg != "" {
		t.Fatalf("host should not be blocked after clearBrowserHosts, got %q", msg)
	}
}
