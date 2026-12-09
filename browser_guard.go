package axon

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
	"sync"
)

// browserHosts remembers which hosts each agent has opened with browser tools.
// Once a site is driven through the browser, shell HTTP calls to that same host
// are refused: they bypass the page the user sees and invite the model to
// "double-check" through the backdoor instead of finishing in the browser.
var browserHosts sync.Map // *Agent -> *sync.Map[host]struct{}

func (a *Agent) clearBrowserHosts() {
	browserHosts.Delete(a)
}

var shellHTTP = regexp.MustCompile(`(?i)\b(curl|wget|invoke-webrequest|iwr|invoke-restmethod|irm|http)\b[^|;&]*?https?://([^/\s'"?:]+)`)

func (a *Agent) noteBrowserURL(name string, raw json.RawMessage) {
	if !strings.HasSuffix(name, "new_page") && !strings.HasSuffix(name, "navigate_page") {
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
	if h == "localhost" || h == "127.0.0.1" || h == "::1" {
		return
	}
	m, _ := browserHosts.LoadOrStore(a, &sync.Map{})
	m.(*sync.Map).Store(h, struct{}{})
}

// browserShellBlock returns a refusal when an exec command fetches a host the
// agent is already operating in the browser.
func (a *Agent) browserShellBlock(name string, raw json.RawMessage) string {
	if name != "bash" && name != "exec" {
		return ""
	}
	m, ok := browserHosts.Load(a)
	if !ok {
		return ""
	}
	var in struct {
		Command string `json:"command"`
	}
	if json.Unmarshal(raw, &in) != nil {
		return ""
	}
	for _, g := range shellHTTP.FindAllStringSubmatch(in.Command, -1) {
		if _, hit := m.(*sync.Map).Load(strings.ToLower(g[2])); hit {
			return "refused: " + g[2] + " is open in the browser. Use the browser tools' own reports as proof; do not fetch the site from the shell. If the page cannot show it, say so and finish."
		}
	}
	return ""
}
