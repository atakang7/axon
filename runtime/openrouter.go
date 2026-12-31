package axon

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/plug/openrouter"
)

// Whether a model accepts image input is a fact the provider publishes, not
// something to guess from its name. OpenRouter lists it per model as
// architecture.input_modalities; other endpoints state it in the config
// (vision: true on the model). Anything unknown is treated as text-only.

var defaultVisionCache openrouter.VisionCache

func openRouterVision(catalogURL string) map[string]bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return defaultVisionCache.Catalog(ctx, catalogURL)
}

// acceptsImages reports whether this client's model takes image parts.
func (c *Client) acceptsImages() bool {
	if v := c.cfg.Provider.Vision; v != nil {
		return *v
	}
	if !openrouter.IsEndpoint(c.baseURL) {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return defaultVisionCache.SupportsVision(ctx, strings.TrimRight(c.baseURL, "/")+"/models", c.cfg.Provider.Model)
}

// selfCard tells the model what it actually is and can do, so it does not
// overreach (seeing images it cannot see) or underuse what it has.
func (c *Client) selfCard() string {
	see := "You cannot see images: never claim to; judge renders by the screenshot tool's reported problems and eval results."
	if c.acceptsImages() {
		see = "You can see images: check your own screenshots and fix what is plainly broken (blank canvas, loader stuck, overlap, cut-off text, the fixes you were given not landing)."
	}
	return "# YOU\nModel: " + c.cfg.Provider.Model + ". " + see + " You own the task end to end: plan it, build it, check it, and finish it."
}

// AppName labels every LLM call so OpenRouter's dashboard shows which app made it.
// Order: AXON_APP env, the Kubernetes namespace, the executable name.
func AppName() string {
	if v := strings.TrimSpace(os.Getenv("AXON_APP")); v != "" {
		return v
	}
	if b, err := os.ReadFile("/var/run/secrets/kubernetes.io/serviceaccount/namespace"); err == nil && len(b) > 0 {
		return strings.TrimSpace(string(b))
	}
	if exe, err := os.Executable(); err == nil {
		// axon.exe, axon.exe.new.26220 (mid-update) and axon.old are all "axon".
		name, _, _ := strings.Cut(filepath.Base(exe), ".")
		return name
	}
	return "axon"
}

// DefaultReferer is the public project URL sent as HTTP-Referer when
// AXON_REFERER is not set.
const DefaultReferer = openrouter.DefaultReferer

// setAttribution adds OpenRouter's app-attribution headers (HTTP-Referer + X-Title).
func setAttribution(h http.Header) {
	openrouter.SetAttribution(h, AppName(), strings.TrimSpace(os.Getenv("AXON_REFERER")))
}

// costRouter adapts plug/openrouter.CostRouter for the root package while
// preserving internal test compatibility.
type costRouter struct {
	inner *openrouter.CostRouter
	url   string
}

func newCostRouter(baseURL, apiKey, model string, maxUSD float64) *costRouter {
	inner := openrouter.NewCostRouter(baseURL, apiKey, model, maxUSD, nil)
	if inner == nil {
		return nil
	}
	return &costRouter{inner: inner, url: inner.URL}
}

func (r *costRouter) route(ctx context.Context, promptTokens int, tools bool) (json.RawMessage, string) {
	if r.url != "" && r.url != r.inner.URL {
		r.inner.URL = r.url
	}
	return r.inner.Route(ctx, promptTokens, tools)
}

func (r *costRouter) observe(prompt, cached, completion int) {
	r.inner.Observe(prompt, cached, completion)
}
