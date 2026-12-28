package model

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

var whoSees openrouter.VisionCache

// AcceptsImages reports whether this client's model takes image parts.
func (c *Client) AcceptsImages() bool {
	if v := c.cfg.Provider.Vision; v != nil {
		return *v
	}
	if !openrouter.IsEndpoint(c.baseURL) {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return whoSees.SupportsVision(ctx, strings.TrimRight(c.baseURL, "/")+"/models", c.cfg.Provider.Model)
}
