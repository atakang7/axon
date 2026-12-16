package axon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// costRouter picks, for one OpenRouter model, the serving provider whose
// estimated cost for the next call is lowest. The same model is sold by dozens
// of providers at prices up to 50x apart on cached input, and OpenRouter's own
// default balancing does not optimise for a cached agent loop.
//
// The estimate is per call: uncached prompt, cached prompt and expected output,
// each at that provider's price. The cache ratio and output size are learned
// from the replies. A provider stays chosen while it is within stickyMargin of
// the best, because moving loses its warm cache.
type costRouter struct {
	url    string
	apiKey string
	maxUSD float64
	http   *http.Client

	mu       sync.Mutex
	eps      []routeEndpoint
	fetched  time.Time
	failed   time.Time
	cache    float64 // learned share of prompt tokens served from cache
	out      float64 // learned completion tokens per call
	current  string
	lastNote string
}

type routeEndpoint struct {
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

// newCostRouter returns nil when the endpoint is not OpenRouter or the model is
// a variant (":free" and the like), which OpenRouter routes itself.
func newCostRouter(baseURL, apiKey, model string, maxUSD float64) *costRouter {
	if !isOpenRouter(baseURL) || model == "" || strings.Contains(model, ":") {
		return nil
	}
	base := strings.TrimRight(baseURL, "/")
	if !strings.HasSuffix(base, "/v1") {
		base += "/v1"
	}
	return &costRouter{
		url:    base + "/models/" + model + "/endpoints",
		apiKey: apiKey,
		maxUSD: maxUSD,
		http:   &http.Client{Timeout: 3 * time.Second},
		cache:  0.8,
		out:    400,
	}
}

// route returns the "provider" body for a call of promptTokens, and a note for
// the caller when the choice changed. It returns nil when there is nothing to
// choose from, leaving OpenRouter's own routing in charge.
func (r *costRouter) route(ctx context.Context, promptTokens int, tools bool) (json.RawMessage, string) {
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
	if r.maxUSD > 0 && ranked[0].cost > r.maxUSD {
		note += fmt.Sprintf(", over the $%.4f cap", r.maxUSD)
	}
	if note == r.lastNote {
		note = ""
	} else {
		r.lastNote = note
	}
	return body, note
}

func (r *costRouter) estimate(e routeEndpoint, prompt int) float64 {
	p := float64(prompt)
	cacheRead := e.CacheRead
	if cacheRead <= 0 {
		cacheRead = e.Prompt
	}
	return p*(1-r.cache)*e.Prompt + p*r.cache*cacheRead + r.out*e.Completion + e.Request
}

// observe learns the cache ratio and output size from one reply.
func (r *costRouter) observe(prompt, cached, completion int) {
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

func (r *costRouter) refresh(ctx context.Context) {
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

func (r *costRouter) fetch(ctx context.Context) ([]routeEndpoint, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.url, nil)
	if err != nil {
		return nil, err
	}
	if r.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+r.apiKey)
	}
	resp, err := r.http.Do(req)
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

	var out []routeEndpoint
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
		out = append(out, routeEndpoint{
			Tag: e.Tag, Prompt: price("prompt"), Completion: price("completion"),
			CacheRead: price("input_cache_read"), Request: price("request"),
			Context: e.Context, Tools: tools, Uptime: up,
		})
	}
	return out, nil
}
