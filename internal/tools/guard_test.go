package tools

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestHostGuardBlocksBrowserHostAndAllowsLoopback(t *testing.T) {
	var g HostGuard
	g.NoteBrowserURL("browser_new_page", json.RawMessage(`{"url":"https://example.com/app"}`))
	g.NoteBrowserURL("browser_navigate_page", json.RawMessage(`{"url":"http://localhost:3000"}`))

	if msg := g.CheckShell("exec", json.RawMessage(`{"command":"curl https://example.com/api"}`)); !strings.Contains(msg, "refused: example.com") {
		t.Fatalf("expected refusal for example.com, got %q", msg)
	}
	if msg := g.CheckShell("exec", json.RawMessage(`{"command":"curl http://localhost:3000/health"}`)); msg != "" {
		t.Fatalf("expected loopback allowed, got %q", msg)
	}
	g.Reset()
	if msg := g.CheckShell("exec", json.RawMessage(`{"command":"curl https://example.com/api"}`)); msg != "" {
		t.Fatalf("expected allowed after Reset, got %q", msg)
	}
}
