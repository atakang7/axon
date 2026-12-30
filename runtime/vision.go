package axon

import (
	"context"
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
