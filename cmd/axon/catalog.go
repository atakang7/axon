package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/atakang7/axon/v2"
	"github.com/atakang7/axon/v2/internal/atomicfile"
	"github.com/atakang7/axon/v2/internal/config"
)

// The model catalog: OpenRouter lists every model and, per model, every
// provider endpoint with its prices. Axon picks from that directly, so the
// config no longer has to name models. Choices (favourites, the selected
// model, the provider route) live in models.json next to axon.yaml.

// openRouterAPI is OpenRouter's public API; a variable so tests can serve it.
var openRouterAPI = "https://openrouter.ai/api/v1"

const (
	catalogTTL      = 6 * time.Hour
	catalogTimeout  = 15 * time.Second
	endpointTimeout = 8 * time.Second
	// minEndpointContext keeps endpoints that fit the agent's 70K input
	// budget plus a long reply.
	minEndpointContext = 100000
)

// modelPrefs are the user's model choices.
type modelPrefs struct {
	Favorites []string `json:"favorites,omitempty"`
	Provider  string   `json:"provider,omitempty"` // axon endpoint name, e.g. "openrouter"
	Model     string   `json:"model,omitempty"`
	// Route is the OpenRouter provider tag chosen for Model. It is never
	// inferred: "" means no provider was chosen for this model, and OpenRouter's
	// own default routes the request.
	Route string `json:"route,omitempty"`
	// Routes remembers the choice per model, so switching models and back
	// restores each one's provider instead of asking again.
	Routes map[string]string `json:"routes,omitempty"`
	// Browser controls isolated Chrome DevTools MCP browser tools. Nil defaults
	// to enabled when a Chrome MCP server is available on the host.
	Browser *bool `json:"browser,omitempty"`
	// Mentor controls the persistent Frontier Web Mentor bridge (ChatGPT,
	// Claude, Gemini Web). Nil defaults to enabled when mentor-bridge.cjs exists.
	Mentor     *bool  `json:"mentor,omitempty"`
	MentorSite string `json:"mentor_site,omitempty"` // "chatgpt" (default), "claude", "gemini"
	Maximizer  bool   `json:"maximizer,omitempty"`   // 3-judge parallel Ideal Maximizer mode
	// ReasoningEffort is the OpenRouter reasoning.effort override ("", "none",
	// "minimal", "low", "medium", "high", "xhigh", "max"). Empty uses config/model default.
	ReasoningEffort  string   `json:"reasoning_effort,omitempty"`
	ExcludeReasoning bool     `json:"exclude_reasoning,omitempty"`
	WebSearch        bool     `json:"web_search,omitempty"`
	Verbosity        string   `json:"verbosity,omitempty"`
	Temperature      *float64 `json:"temperature,omitempty"`
	ProviderSort     string   `json:"provider_sort,omitempty"`
	ProviderZDR      bool     `json:"provider_zdr,omitempty"`
	MiddleOut        bool     `json:"middle_out,omitempty"`
	// Mode preserves the user's saved mode ("default" or "agile") across prefs saves.
	Mode string `json:"mode,omitempty"`
	// Theme remembers the user's chosen TUI color palette ("signal", "cobalt", etc.).
	Theme string `json:"theme,omitempty"`
}

// routeFor is the provider tag remembered for model, or "" when none was
// chosen. The older single-model field counts for the model it belongs to.
func (p modelPrefs) routeFor(model string) string {
	if tag := p.Routes[model]; tag != "" {
		return tag
	}
	if p.Model == model {
		return p.Route
	}
	return ""
}

// setRoute remembers tag as the provider chosen for model. An empty tag
// forgets the choice rather than guessing one.
func (p *modelPrefs) setRoute(model, tag string) {
	p.Model, p.Route = model, tag
	if tag == "" {
		delete(p.Routes, model)
		return
	}
	if p.Routes == nil {
		p.Routes = map[string]string{}
	}
	p.Routes[model] = tag
}

// useRouteFor points the single-model fields at model and its remembered
// provider, so switching models restores that model's route.
func (p *modelPrefs) useRouteFor(model string) {
	p.Model = model
	p.Route = p.routeFor(model)
}

func prefsPath() string {
	if dir := config.UserDir(); dir != "" {
		return filepath.Join(dir, "models.json")
	}
	return ""
}

func loadModelPrefs() modelPrefs {
	path := prefsPath()
	if path == "" {
		return modelPrefs{}
	}
	// Every change saves the whole file again, so one that can't be read must
	// not pass for an empty one. Load says so and keeps it.
	p, _ := atomicfile.Load[modelPrefs](path)
	return *p
}

func saveModelPrefs(p modelPrefs) error {
	path := prefsPath()
	if path == "" {
		return fmt.Errorf("no user config directory to save model preferences in")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, _ := json.MarshalIndent(p, "", "  ") // plain fields: cannot fail
	return axon.WriteFileAtomic(path, data)
}

func (p *modelPrefs) setFavorite(id string, on bool) {
	out := p.Favorites[:0:0]
	for _, f := range p.Favorites {
		if f != id {
			out = append(out, f)
		}
	}
	if on {
		out = append(out, id)
	}
	p.Favorites = out
}

// catalogModel is one OpenRouter model. Prices are USD per token.
type catalogModel struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	Context    int     `json:"context"`
	Prompt     float64 `json:"prompt"`
	Completion float64 `json:"completion"`
	CacheRead  float64 `json:"cache_read"`
	Tools      bool    `json:"tools"`
	Vision     bool    `json:"vision,omitempty"`
	// Variable marks router models (openrouter/auto, …) priced "-1": they
	// bill whatever model they route to, so they are never free.
	Variable bool `json:"variable,omitempty"`
}

type rawArchitecture struct {
	Modality        string   `json:"modality"`
	InputModalities []string `json:"input_modalities"`
}

func (a rawArchitecture) vision() bool {
	for _, m := range a.InputModalities {
		if strings.EqualFold(m, "image") {
			return true
		}
	}
	left, _, _ := strings.Cut(strings.ToLower(a.Modality), "->")
	return strings.Contains(left, "image")
}

type rawPricing struct {
	Prompt         string `json:"prompt"`
	Completion     string `json:"completion"`
	InputCacheRead string `json:"input_cache_read"`
}

func price(s string) float64 {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 { // OpenRouter uses -1 for "variable" router pricing; see variable
		return 0
	}
	return f
}

// variable reports router pricing: the cost is the routed model's, unknown here.
func (p rawPricing) variable() bool {
	in, _ := strconv.ParseFloat(p.Prompt, 64)
	out, _ := strconv.ParseFloat(p.Completion, 64)
	return in < 0 || out < 0
}

func hasTools(params []string) bool {
	for _, p := range params {
		if p == "tools" {
			return true
		}
	}
	return false
}

// loadCatalog returns OpenRouter's model list, from a cache younger than
// catalogTTL when there is one, refreshed otherwise. A failed refresh falls
// back to a stale cache rather than an empty picker.
func loadCatalog(ctx context.Context) ([]catalogModel, error) {
	cache := ""
	if dir := config.UserDir(); dir != "" {
		cache = filepath.Join(dir, "catalog-v3.json") // v3 records vision input modality
	}
	var cached struct {
		Fetched time.Time      `json:"fetched"`
		Models  []catalogModel `json:"models"`
	}
	if cache != "" {
		if data, err := os.ReadFile(cache); err == nil && json.Unmarshal(data, &cached) == nil && time.Since(cached.Fetched) < catalogTTL && len(cached.Models) > 0 {
			return cached.Models, nil
		}
	}
	models, err := fetchCatalog(ctx)
	if err != nil {
		if len(cached.Models) > 0 {
			return cached.Models, nil
		}
		return nil, err
	}
	if cache != "" {
		cached.Fetched, cached.Models = time.Now(), models
		if data, err := json.Marshal(cached); err == nil {
			_ = os.MkdirAll(filepath.Dir(cache), 0o755)
			_ = axon.WriteFileAtomic(cache, data)
		}
	}
	return models, nil
}

func fetchCatalog(ctx context.Context) ([]catalogModel, error) {
	var body struct {
		Data []struct {
			ID            string          `json:"id"`
			Name          string          `json:"name"`
			ContextLength int             `json:"context_length"`
			Pricing       rawPricing      `json:"pricing"`
			Params        []string        `json:"supported_parameters"`
			Architecture  rawArchitecture `json:"architecture"`
		} `json:"data"`
	}
	if err := getJSON(ctx, openRouterAPI+"/models", catalogTimeout, &body); err != nil {
		return nil, err
	}
	out := make([]catalogModel, 0, len(body.Data))
	for _, m := range body.Data {
		out = append(out, catalogModel{ID: m.ID, Name: m.Name, Context: m.ContextLength,
			Prompt: price(m.Pricing.Prompt), Completion: price(m.Pricing.Completion), CacheRead: price(m.Pricing.InputCacheRead), Tools: hasTools(m.Params),
			Vision: m.Architecture.vision(), Variable: m.Pricing.variable()})
	}
	return out, nil
}

// cachedCatalogModels reads the on-disk catalog without making a network call,
// so bridge state queries never block on OpenRouter.
func cachedCatalogModels() []catalogModel {
	dir := config.UserDir()
	if dir == "" {
		return nil
	}
	var cached struct {
		Models []catalogModel `json:"models"`
	}
	if data, err := os.ReadFile(filepath.Join(dir, "catalog-v3.json")); err == nil && json.Unmarshal(data, &cached) == nil {
		return cached.Models
	}
	return nil
}

// modelSupportsVision reports whether provider/model accepts image parts.
// On OpenRouter, the catalog's input_modalities is authoritative when cached;
// anything not in it is treated as text-only (no guessing from names).
func modelSupportsVision(settings axon.Settings, provider, model string) bool {
	if model == "" {
		return false
	}
	if isOpenRouterEndpoint(settings, provider) {
		base, _, _ := strings.Cut(model, ":")
		for _, m := range cachedCatalogModels() {
			if m.ID == model || m.ID == base {
				return m.Vision
			}
		}
	}
	return false
}

func getJSON(ctx context.Context, url string, timeout time.Duration, into any) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", url, resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(into)
}

// isFree reports a model OpenRouter serves at no charge (":free" variants and
// zero-priced models). Routers with variable pricing bill the model they pick.
func isFree(m catalogModel) bool {
	return !m.Variable && (strings.HasSuffix(m.ID, ":free") || (m.Prompt == 0 && m.Completion == 0))
}

// freeModels are every free model, tools or not: the pruner only needs JSON.
func freeModels(models []catalogModel) []catalogModel {
	var out []catalogModel
	for _, m := range models {
		if isFree(m) {
			out = append(out, m)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// searchCatalog returns tool-capable models matching every word of query
// (only free ones when freeOnly), favourites first, then by name; at most
// limit. The limit used to be 60, which cut the list off before most free
// models in alphabetical order.
func searchCatalog(models []catalogModel, query string, favorites []string, limit int, freeOnly ...bool) []catalogModel {
	fav := map[string]bool{}
	for _, f := range favorites {
		fav[f] = true
	}
	words := strings.Fields(strings.ToLower(query))
	var out []catalogModel
	for _, m := range models {
		if !m.Tools || (len(freeOnly) > 0 && freeOnly[0] && !isFree(m)) {
			continue
		}
		hay := strings.ToLower(m.ID + " " + m.Name)
		ok := true
		for _, w := range words {
			if !strings.Contains(hay, w) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, m)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if fav[out[i].ID] != fav[out[j].ID] {
			return fav[out[i].ID]
		}
		return out[i].Name < out[j].Name
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	} else if limit <= 0 {
		return nil
	}
	return out
}

// modelEndpoint is one provider serving a model, with its expected cost per
// request for this session's usage.
type modelEndpoint struct {
	Provider   string  `json:"provider"`
	Tag        string  `json:"tag"`
	Context    int     `json:"context"`
	Prompt     float64 `json:"prompt"`
	Completion float64 `json:"completion"`
	CacheRead  float64 `json:"cache_read"`
	Caching    bool    `json:"caching"`
	Tools      bool    `json:"tools"`
	Uptime     float64 `json:"uptime"`
	Status     int     `json:"status"`
	Quant      string  `json:"quantization,omitempty"`
	Variable   bool    `json:"variable,omitempty"`
	// Speed is the provider's p90 throughput over the last 30 minutes, in
	// tokens per second; 0 when OpenRouter has no figure.
	Speed      float64 `json:"speed,omitempty"`
	Eligible   bool    `json:"eligible"`
	CostPerReq float64 `json:"cost_per_request"`
}

func fetchEndpoints(ctx context.Context, model string) ([]modelEndpoint, error) {
	var body struct {
		Data struct {
			Endpoints []struct {
				ProviderName string     `json:"provider_name"`
				Tag          string     `json:"tag"`
				Context      int        `json:"context_length"`
				Pricing      rawPricing `json:"pricing"`
				Params       []string   `json:"supported_parameters"`
				Status       int        `json:"status"`
				Uptime30m    *float64   `json:"uptime_last_30m"`
				Implicit     bool       `json:"supports_implicit_caching"`
				Quantization string     `json:"quantization"`
				Throughput   *struct {
					P90 float64 `json:"p90"`
				} `json:"throughput_last_30m"`
			} `json:"endpoints"`
		} `json:"data"`
	}
	if err := getJSON(ctx, openRouterAPI+"/models/"+model+"/endpoints", endpointTimeout, &body); err != nil {
		return nil, err
	}
	var out []modelEndpoint
	for _, e := range body.Data.Endpoints {
		ep := modelEndpoint{Provider: e.ProviderName, Tag: e.Tag, Context: e.Context, Prompt: price(e.Pricing.Prompt),
			Completion: price(e.Pricing.Completion), CacheRead: price(e.Pricing.InputCacheRead), Tools: hasTools(e.Params),
			Status: e.Status, Quant: e.Quantization, Uptime: -1, Variable: e.Pricing.variable()}
		ep.Caching = e.Implicit || ep.CacheRead > 0
		if e.Uptime30m != nil {
			ep.Uptime = *e.Uptime30m
		}
		if e.Throughput != nil {
			ep.Speed = e.Throughput.P90
		}
		if ep.Tag == "" {
			ep.Tag = strings.ToLower(ep.Provider)
		}
		out = append(out, ep)
	}
	return out, nil
}

// usageProfile is what one request of this session costs in tokens.
type usageProfile struct {
	Input, Output float64
	HitRate       float64 // share of input served from the prompt cache
}

// profileOf derives the profile from a session's accounting. Without data it
// assumes a typical agent request: a large, mostly repeated prompt and a
// short reply.
func profileOf(s *axon.Session) usageProfile {
	if s == nil || s.Requests == 0 || s.PromptTokens == 0 {
		// Agent sessions measured 74-84% cache hits (eval, 2026-10-28).
		return usageProfile{Input: 30000, Output: 1500, HitRate: 0.8}
	}
	n := float64(s.Requests)
	return usageProfile{Input: float64(s.PromptTokens) / n, Output: float64(s.CompletionTokens) / n,
		HitRate: min(1, float64(s.CachedTokens)/float64(s.PromptTokens))}
}

// costPerRequest is the expected USD cost of one request on e:
//
//	input × ((1 − h) × prompt + h × cache_read) + output × completion
//
// h is the cache hit rate, taken as zero where the endpoint does not cache.
// Staying on one provider is also what keeps the hit rate high.
func costPerRequest(e modelEndpoint, u usageProfile) float64 {
	h, cache := u.HitRate, e.CacheRead
	if !e.Caching {
		h = 0
	}
	if cache <= 0 {
		cache = e.Prompt
	}
	return u.Input*((1-h)*e.Prompt+h*cache) + u.Output*e.Completion
}

// rankEndpoints fills costs and eligibility and returns the index of the
// cheapest eligible endpoint (tools, context for the budget, up), or -1.
// Ties go to the higher uptime.
func rankEndpoints(eps []modelEndpoint, u usageProfile) int {
	fastest := 0.0
	for i := range eps {
		e := &eps[i]
		e.CostPerReq = costPerRequest(*e, u)
		// An unknown price cannot be ranked, and must never look like zero.
		e.Eligible = !e.Variable && e.Tools && e.Context >= minEndpointContext && e.Status >= 0 && (e.Uptime < 0 || e.Uptime >= 90)
		if e.Eligible && e.Speed > fastest {
			fastest = e.Speed
		}
	}
	// The route is chosen once per session and kept, so the provider's cache
	// keeps serving the growing prefix. When a fast endpoint caches, one that
	// does not is never chosen: it would pay the whole context every request.
	cachingFast := false
	for _, e := range eps {
		if u.HitRate > 0 && e.Eligible && e.Caching && (fastest == 0 || e.Speed >= fastest*minSpeedShare) {
			cachingFast = true
		}
	}
	// Cheapest among the fast: the cheapest endpoint alone was often the
	// slowest. An agent waits on every reply, and a reply's tail speed sets
	// how long a turn takes: on 2026-10-28 MiMo's cheapest provider ran at
	// 13 tokens/s at p90 against 24 for the fastest, and GLM 5.3 Flash's at
	// 23 against 71. Endpoints within minSpeedShare of the fastest p90
	// compete on price; without speed figures, price alone decides.
	best := -1
	for i := range eps {
		e := &eps[i]
		if !e.Eligible || (fastest > 0 && e.Speed < fastest*minSpeedShare) || (cachingFast && !e.Caching) {
			continue
		}
		if best < 0 || e.CostPerReq < eps[best].CostPerReq || (e.CostPerReq == eps[best].CostPerReq && e.Uptime > eps[best].Uptime) {
			best = i
		}
	}
	return best
}

// minSpeedShare is how close to the fastest endpoint's p90 throughput an
// endpoint must be to be chosen by price.
const minSpeedShare = 0.6

// resolveRoute returns the provider tag to route model to: the one the user
// chose for that model. Nothing is chosen automatically — ranking silently
// moved the user off the provider they had picked whenever another endpoint
// came out cheaper, and the memory of their choice was lost with it. The
// decision stays theirs and is remembered per model.
//
// "" means no choice was stored, so OpenRouter's own default routes the
// request. A provider that is not OpenRouter is never routed.
func resolveRoute(settings axon.Settings, provider, model string, prefs modelPrefs) string {
	if !isOpenRouterEndpoint(settings, provider) || strings.Contains(model, ":") {
		return ""
	}
	return prefs.routeFor(model)
}

func isOpenRouterEndpoint(settings axon.Settings, provider string) bool {
	e, ok := settings.Providers[provider]
	return ok && strings.Contains(e.BaseURL, "openrouter.ai")
}
