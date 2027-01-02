package browser

import (
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/atakang7/axon/agents/coder/config"
)

// Browser selection, first match wins:
//  1. this machine's Chrome through the Browser Bridge extension
//  2. AXON_BROWSER_ENDPOINTS: comma-separated DevTools URLs in priority order
//     (e.g. the user's PC browser over a tunnel, then a sandbox browser);
//     the first one that answers is used
//  3. no browser: the agent runs without browser tools
//
// Addresses live only in the environment, never in code or prompts.
const browserEndpointsEnv = "AXON_BROWSER_ENDPOINTS"

// PickServer returns the best available browser MCP server (local Chrome bridge
// first, then AXON_BROWSER_ENDPOINTS fallback, or nil).
func PickServer() *config.MCPServer { return pickBrowserServer() }

func pickBrowserServer() *config.MCPServer {
	if srv := discoverBrowserServer(); srv != nil {
		return srv
	}
	if url := firstLiveEndpoint(os.Getenv(browserEndpointsEnv)); url != "" {
		return remoteBrowserServer(url)
	}
	return nil
}

// firstLiveEndpoint returns the first DevTools URL whose /json/version answers.
func firstLiveEndpoint(list string) string {
	client := &http.Client{Timeout: 1500 * time.Millisecond}
	for _, u := range strings.Split(list, ",") {
		u = strings.TrimRight(strings.TrimSpace(u), "/")
		if u == "" {
			continue
		}
		resp, err := client.Get(u + "/json/version")
		if err != nil {
			continue
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			return u
		}
	}
	return ""
}

func remoteBrowserServer(url string) *config.MCPServer {
	npx := "npx"
	if p, err := exec.LookPath("npx"); err == nil {
		npx = p
	}
	return &config.MCPServer{
		Command:    npx,
		Args:       []string{"-y", "chrome-devtools-mcp@latest", "--browserUrl", url},
		IsolateEnv: true,
	}
}
