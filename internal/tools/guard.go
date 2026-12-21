// Package tools provides workspace-tool primitives and execution guards.
package tools

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"github.com/atakang7/axon/v2/internal/netx"
)

var shellHTTP = regexp.MustCompile(`(?i)\b(curl|wget|invoke-webrequest|iwr|invoke-restmethod|irm|http)\b[^|;&]*?https?://([^/\s'"?:]+)`)

// HostGuard tracks non-loopback hosts opened via browser tools for a single
// agent instance and blocks shell HTTP backdoor calls to those same hosts.
// Zero value is ready for concurrent use.
type HostGuard struct {
	mu    sync.RWMutex
	hosts map[string]struct{}
}

// Reset clears all recorded browser hosts.
func (g *HostGuard) Reset() {
	g.mu.Lock()
	g.hosts = nil
	g.mu.Unlock()
}

// NoteBrowserURL records the target host when toolName opens or navigates a
// browser page.
func (g *HostGuard) NoteBrowserURL(toolName string, raw json.RawMessage) {
	if !strings.HasSuffix(toolName, "new_page") && !strings.HasSuffix(toolName, "navigate_page") {
		return
	}
	var in struct {
		URL string `json:"url"`
	}
	if json.Unmarshal(raw, &in) != nil || in.URL == "" {
		return
	}
	u, err := url.Parse(in.URL)
	if err != nil || u.Hostname() == "" {
		return
	}
	h := strings.ToLower(u.Hostname())
	if netx.IsLoopbackHost(h) {
		return
	}
	g.mu.Lock()
	if g.hosts == nil {
		g.hosts = map[string]struct{}{}
	}
	g.hosts[h] = struct{}{}
	g.mu.Unlock()
}

// CheckShell returns a refusal message when a shell command tries to fetch a
// host already being driven in the browser.
func (g *HostGuard) CheckShell(toolName string, raw json.RawMessage) string {
	if toolName != "bash" && toolName != "exec" {
		return ""
	}
	g.mu.RLock()
	hasAny := len(g.hosts) > 0
	g.mu.RUnlock()
	if !hasAny {
		return ""
	}
	var in struct {
		Command string `json:"command"`
	}
	if json.Unmarshal(raw, &in) != nil {
		return ""
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	for _, m := range shellHTTP.FindAllStringSubmatch(in.Command, -1) {
		if _, hit := g.hosts[strings.ToLower(m[2])]; hit {
			return "refused: " + m[2] + " is open in the browser. Use the browser tools' own reports as proof; do not fetch the site from the shell. If the page cannot show it, say so and finish."
		}
	}
	return ""
}
