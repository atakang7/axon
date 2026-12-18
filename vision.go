package axon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Whether a model accepts image input is a fact the provider publishes, not
// something to guess from its name. OpenRouter lists it per model as
// architecture.input_modalities; other endpoints state it in the config
// (vision: true on the model). Anything unknown is treated as text-only.

var (
	visionMu    sync.Mutex
	visionCache = map[string]map[string]bool{} // catalog URL -> model id -> accepts images
)

// acceptsImages reports whether this client's model takes image parts.
func (c *Client) acceptsImages() bool {
	if v := c.cfg.Provider.Vision; v != nil {
		return *v
	}
	u, err := url.Parse(c.baseURL)
	if err != nil || !strings.EqualFold(u.Hostname(), "openrouter.ai") {
		return false
	}
	model := c.cfg.Provider.Model
	base, _, _ := strings.Cut(model, ":")
	cat := openRouterVision(strings.TrimRight(c.baseURL, "/") + "/models")
	if v, ok := cat[model]; ok {
		return v
	}
	return cat[base]
}

// openRouterVision fetches the catalog's input modalities once per process
// and URL. A failed fetch is not cached, so the next request tries again.
func openRouterVision(catalogURL string) map[string]bool {
	visionMu.Lock()
	m, ok := visionCache[catalogURL]
	visionMu.Unlock()
	if ok {
		return m
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, catalogURL, nil)
	if err != nil {
		return nil
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var body struct {
		Data []struct {
			ID           string `json:"id"`
			Architecture struct {
				InputModalities []string `json:"input_modalities"`
			} `json:"architecture"`
		} `json:"data"`
	}
	if json.NewDecoder(resp.Body).Decode(&body) != nil {
		return nil
	}
	m = make(map[string]bool, len(body.Data))
	for _, d := range body.Data {
		for _, in := range d.Architecture.InputModalities {
			if in == "image" {
				m[d.ID] = true
			}
		}
		if !m[d.ID] {
			m[d.ID] = false
		}
	}
	visionMu.Lock()
	visionCache[catalogURL] = m
	visionMu.Unlock()
	return m
}

// selfCard tells the model what it actually is and can do, so it does not
// overreach (seeing images it cannot see) or underuse what it has.
func (c *Client) selfCard() string {
	see := "You cannot see images: never claim to; send screenshots to brother or council and act on their answer."
	if c.acceptsImages() {
		see = "You can see images: check your own screenshots and fix what is plainly broken (blank canvas, loader stuck, overlap, cut-off text, the fixes you were given not landing). Taste and the final YES are brother's."
	}
	return "# YOU\nModel: " + c.cfg.Provider.Model + ". " + see + " You own the task and execute it fast; brother controls the direction, the taste and the final YES; council answers hard reasoning and checks whether it works."
}
