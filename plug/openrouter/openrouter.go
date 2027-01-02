// Package openrouter is Axon's first-class native plug for OpenRouter:
// endpoint detection, attribution headers, vision capability lookup,
// dynamic cost-optimal provider routing, and embeddings.
//
// Core packages never depend on OpenRouter-specific behavior directly; they
// talk to narrow interfaces, and openrouter plugs in when configured.
package openrouter

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/plug/internal/netx"
)

// DefaultBaseURL is OpenRouter's public OpenAI-compatible API root.
const DefaultBaseURL = "https://openrouter.ai/api/v1"

// DefaultReferer is the public project URL sent when no custom referer is set.
const DefaultReferer = "https://github.com/atakang7/axon"

// IsEndpoint reports whether baseURL points at OpenRouter.
func IsEndpoint(baseURL string) bool {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Hostname(), "openrouter.ai")
}

// SetAttribution adds OpenRouter's app-attribution headers (HTTP-Referer + X-Title).
func SetAttribution(h http.Header, app, referer string) {
	if h == nil {
		return
	}
	if strings.TrimSpace(app) == "" {
		app = "axon"
	}
	if strings.TrimSpace(referer) == "" {
		referer = DefaultReferer
	}
	h.Set("HTTP-Referer", referer)
	h.Set("X-Title", "axon:"+app)
}

// ---------------------------------------------------------------------------
// Vision Capability Cache
// ---------------------------------------------------------------------------

// VisionCache caches per-catalog model image-input support.
// Zero value is usable.
type VisionCache struct {
	Client *http.Client

	mu    sync.Mutex
	cache map[string]map[string]bool // catalogURL -> modelID -> acceptsImages
}

// SupportsVision reports whether model accepts image inputs according to
// OpenRouter's catalog at catalogURL. Failed fetches are not cached.
func (v *VisionCache) SupportsVision(ctx context.Context, catalogURL, model string) bool {
	cat := v.catalog(ctx, catalogURL)
	if len(cat) == 0 {
		return false
	}
	if ok, exists := cat[model]; exists {
		return ok
	}
	base, _, _ := strings.Cut(model, ":")
	return cat[base]
}

// Catalog returns the cached model->vision map for catalogURL, fetching it
// once on demand. Failed fetches are not cached.
func (v *VisionCache) Catalog(ctx context.Context, catalogURL string) map[string]bool {
	return v.catalog(ctx, catalogURL)
}

func (v *VisionCache) catalog(ctx context.Context, catalogURL string) map[string]bool {
	v.mu.Lock()
	if v.cache != nil {
		if m, ok := v.cache[catalogURL]; ok {
			v.mu.Unlock()
			return m
		}
	}
	v.mu.Unlock()

	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, catalogURL, nil)
	if err != nil {
		return nil
	}
	hc := v.Client
	if hc == nil {
		hc = netx.NewClient(netx.Options{Timeout: 5 * time.Second})
	}
	resp, err := hc.Do(req)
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
	m := make(map[string]bool, len(body.Data))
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
	v.mu.Lock()
	if v.cache == nil {
		v.cache = map[string]map[string]bool{}
	}
	v.cache[catalogURL] = m
	v.mu.Unlock()
	return m
}

// ---------------------------------------------------------------------------
// Cost Router
// ---------------------------------------------------------------------------

// CostRouter picks, for one OpenRouter model, the serving provider whose
// estimated cost for the next call is lowest.
type CostRouter struct {
	URL    string
	APIKey string
	MaxUSD float64
	HTTP   *http.Client

	mu       sync.Mutex
	eps      []RouteEndpoint
	fetched  time.Time
	failed   time.Time
	cache    float64 // learned share of prompt tokens served from cache
	out      float64 // learned completion tokens per call
	current  string
	lastNote string
}

// RouteEndpoint describes one OpenRouter serving provider's pricing & health.
type RouteEndpoint struct {
	Tag        string
	Prompt     float64 // USD per token
	Completion float64
	CacheRead  float64
	Request    float64
	Context    int
	Tools      bool
	Uptime     float64 // percent, last 30 minutes; 100 when unknown
}

const (
	routeCatalogTTL = 10 * time.Minute
	routeFailureTTL = time.Minute
	routeMinUptime  = 90
	stickyMargin    = 1.25
	routeFanout     = 3
)

// NewCostRouter returns nil when baseURL is not OpenRouter or model is a
// variant (":free" and the like), which OpenRouter routes itself.
func NewCostRouter(baseURL, apiKey, model string, maxUSD float64, hc *http.Client) *CostRouter {
	if !IsEndpoint(baseURL) || model == "" || strings.Contains(model, ":") {
		return nil
	}
	base := strings.TrimRight(baseURL, "/")
	if !strings.HasSuffix(base, "/v1") {
		base += "/v1"
	}
	if hc == nil {
		hc = netx.NewClient(netx.Options{Timeout: 3 * time.Second})
	}
	return &CostRouter{
		URL:    base + "/models/" + model + "/endpoints",
		APIKey: apiKey,
		MaxUSD: maxUSD,
		HTTP:   hc,
		cache:  0.8,
		out:    400,
	}
}

// Route returns the "provider" JSON payload for a call of promptTokens, and a
// human-readable note when the choice changed.
func (r *CostRouter) Route(ctx context.Context, promptTokens int, tools bool) (json.RawMessage, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.refresh(ctx)

	type scored struct {
		tag  string
		cost float64
	}
	var ranked []scored
	for _, e := range r.eps {
		if e.Uptime < routeMinUptime || (tools && !e.Tools) || (e.Context > 0 && promptTokens > e.Context) {
			continue
		}
		ranked = append(ranked, scored{e.Tag, r.estimate(e, promptTokens)})
	}
	if len(ranked) == 0 {
		return nil, ""
	}
	sort.SliceStable(ranked, func(i, j int) bool { return ranked[i].cost < ranked[j].cost })

	best := ranked[0]
	for i, s := range ranked {
		if s.tag == r.current && s.cost <= best.cost*stickyMargin {
			ranked[0], ranked[i] = ranked[i], ranked[0]
			break
		}
	}
	r.current = ranked[0].tag

	order := make([]string, 0, routeFanout)
	for _, s := range ranked[:min(routeFanout, len(ranked))] {
		order = append(order, s.tag)
	}
	body, _ := json.Marshal(map[string]any{"order": order, "allow_fallbacks": true})

	note := "cheapest provider " + r.current + fmt.Sprintf(", ~$%.4f/call", ranked[0].cost)
	if r.MaxUSD > 0 && ranked[0].cost > r.MaxUSD {
		note += fmt.Sprintf(", over the $%.4f cap", r.MaxUSD)
	}
	if note == r.lastNote {
		note = ""
	} else {
		r.lastNote = note
	}
	return body, note
}

func (r *CostRouter) estimate(e RouteEndpoint, prompt int) float64 {
	p := float64(prompt)
	cacheRead := e.CacheRead
	if cacheRead <= 0 {
		cacheRead = e.Prompt
	}
	return p*(1-r.cache)*e.Prompt + p*r.cache*cacheRead + r.out*e.Completion + e.Request
}

// Observe learns the cache ratio and output size from one reply.
func (r *CostRouter) Observe(prompt, cached, completion int) {
	if prompt <= 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cache = 0.7*r.cache + 0.3*min(1, float64(cached)/float64(prompt))
	if completion > 0 {
		r.out = 0.7*r.out + 0.3*float64(completion)
	}
}

// LearnedStats returns the router's current learned cache ratio and average
// completion token count.
func (r *CostRouter) LearnedStats() (cacheRatio, avgCompletion float64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cache, r.out
}

func (r *CostRouter) refresh(ctx context.Context) {
	now := time.Now()
	if now.Sub(r.fetched) < routeCatalogTTL || now.Sub(r.failed) < routeFailureTTL {
		return
	}
	eps, err := r.fetch(ctx)
	if err != nil || len(eps) == 0 {
		r.failed = now
		return
	}
	r.eps, r.fetched = eps, now
}

func (r *CostRouter) fetch(ctx context.Context) ([]RouteEndpoint, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.URL, nil)
	if err != nil {
		return nil, err
	}
	if r.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+r.APIKey)
	}
	hc := r.HTTP
	if hc == nil {
		hc = netx.NewClient(netx.Options{Timeout: 3 * time.Second})
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("endpoints: %s", resp.Status)
	}

	var doc struct {
		Data struct {
			Endpoints []struct {
				Tag       string            `json:"tag"`
				Pricing   map[string]string `json:"pricing"`
				Context   int               `json:"context_length"`
				Params    []string          `json:"supported_parameters"`
				Status    *int              `json:"status"`
				Uptime30m *float64          `json:"uptime_last_30m"`
			} `json:"endpoints"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		return nil, err
	}

	var out []RouteEndpoint
	for _, e := range doc.Data.Endpoints {
		if e.Tag == "" || (e.Status != nil && *e.Status < 0) {
			continue
		}
		price := func(k string) float64 { v, _ := strconv.ParseFloat(e.Pricing[k], 64); return v }
		up := 100.0
		if e.Uptime30m != nil {
			up = *e.Uptime30m
		}
		tools := false
		for _, p := range e.Params {
			if p == "tools" {
				tools = true
				break
			}
		}
		out = append(out, RouteEndpoint{
			Tag: e.Tag, Prompt: price("prompt"), Completion: price("completion"),
			CacheRead: price("input_cache_read"), Request: price("request"),
			Context: e.Context, Tools: tools, Uptime: up,
		})
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// Embeddings
// ---------------------------------------------------------------------------

// Embedder calls OpenRouter's /embeddings endpoint.
type Embedder struct {
	BaseURL string
	APIKey  string
	Model   string
	Dims    int
	App     string
	Referer string
	HTTP    *http.Client
}

// One embeds a single text string into a dense vector.
func (e *Embedder) One(ctx context.Context, text string) ([]float32, error) {
	base := strings.TrimRight(e.BaseURL, "/")
	if base == "" {
		base = DefaultBaseURL
	}
	if !strings.HasSuffix(base, "/v1") {
		base += "/v1"
	}
	model := e.Model
	if model == "" {
		model = "openai/text-embedding-3-small"
	}
	dims := e.Dims
	if dims <= 0 {
		dims = 512
	}
	body, _ := json.Marshal(map[string]any{"model": model, "input": text, "dimensions": dims})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/embeddings", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if e.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+e.APIKey)
	}
	SetAttribution(req.Header, e.App, e.Referer)
	req.Header.Set("Content-Type", "application/json")
	hc := e.HTTP
	if hc == nil {
		hc = netx.NewClient(netx.Options{Timeout: 20 * time.Second})
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out struct {
		Data []struct {
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("embeddings: %s: %w", resp.Status, err)
	}
	if out.Error != nil || len(out.Data) == 0 {
		msg := resp.Status
		if out.Error != nil {
			msg = out.Error.Message
		}
		return nil, fmt.Errorf("embeddings: %s", msg)
	}
	return out.Data[0].Embedding, nil
}
