package openrouter

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	axon "github.com/atakang7/axon/v2/runtime"
)

// Default is the standard OpenRouter model plug, registered automatically when
// plug/openrouter is imported.
var Default = NewPlug()

func init() {
	axon.RegisterModelPlug(Default)
}

const defaultMaxCallUSD = 0.002

type routeCtxKey struct{}

// Plug implements axon.ModelPlug and axon.EmbedderPlug for OpenRouter.
type Plug struct {
	Vision    VisionCache
	Transport http.RoundTripper // optional; used by tests
}

// NewPlug returns a ready OpenRouter plug.
func NewPlug() *Plug { return &Plug{} }

// Name returns "openrouter".
func (p *Plug) Name() string { return "openrouter" }

// Matches reports whether endpoint targets OpenRouter.
func (p *Plug) Matches(endpointName string, ep axon.Endpoint) bool {
	if IsEndpoint(ep.BaseURL) {
		return true
	}
	lower := strings.ToLower(strings.TrimRight(ep.BaseURL, "/"))
	if strings.HasSuffix(lower, "/openrouter.ai") || strings.Contains(lower, "/openrouter.ai/") {
		return true
	}
	return strings.EqualFold(endpointName, "openrouter") && ep.BaseURL == ""
}

// AllowsUnlistedModels returns true because OpenRouter's live catalog is the
// authority for available models.
func (p *Plug) AllowsUnlistedModels() bool { return true }

// Controls returns OpenRouter's own switches. Every window draws from this list.
func (p *Plug) Controls() []axon.ModelControl {
	return []axon.ModelControl{
		{
			Key:        "web_search",
			Kind:       axon.ControlBool,
			Label:      "Web search",
			Help:       "toggle OpenRouter web search plugin",
			Command:    "/web",
			Badge:      "web",
			BadgeStyle: "on",
			Quick:      true,
		},
		{
			Key:     "exclude_reasoning",
			Kind:    axon.ControlBool,
			Label:   "Hide thoughts",
			Help:    "toggle excluding reasoning tokens from responses",
			Command: "/hide-thinking",
		},
		{
			Key:        "provider_zdr",
			Kind:       axon.ControlBool,
			Label:      "ZDR",
			Help:       "toggle OpenRouter Zero Data Retention routing",
			Command:    "/zdr",
			Badge:      "zdr",
			BadgeStyle: "warn",
		},
		{
			Key:     "middle_out",
			Kind:    axon.ControlBool,
			Label:   "Middle-out",
			Help:    "toggle OpenRouter middle-out prompt compression",
			Command: "/middleout",
		},
		{
			Key:     "verbosity",
			Kind:    axon.ControlChoice,
			Label:   "Verbosity",
			Help:    "set OpenRouter response verbosity",
			Command: "/verbosity",
			Choices: []axon.ControlOption{
				{Value: "", Label: "Auto"},
				{Value: "low", Label: "Low"},
				{Value: "medium", Label: "Med"},
				{Value: "high", Label: "Hi"},
				{Value: "max", Label: "Max"},
			},
		},
		{
			Key:     "provider_sort",
			Kind:    axon.ControlChoice,
			Label:   "Provider sort",
			Help:    "set OpenRouter provider routing sort",
			Command: "/sort",
			Choices: []axon.ControlOption{
				{Value: "", Label: "Auto"},
				{Value: "price", Label: "Price"},
				{Value: "throughput", Label: "Speed"},
				{Value: "latency", Label: "Fast"},
			},
		},
	}
}

// ValidateOption checks a single OpenRouter control option value.
func (p *Plug) ValidateOption(key string, value any) error {
	return axon.ValidateControlValue(p.Controls(), key, value)
}

// NewEmbedder returns an OpenRouter embeddings client when ep has an API key.
func (p *Plug) NewEmbedder(ep axon.Endpoint) axon.TextEmbedder {
	if ep.APIKey == "" {
		return nil
	}
	base := strings.TrimRight(ep.BaseURL, "/")
	if base == "" {
		base = DefaultBaseURL
	}
	return &Embedder{
		BaseURL: base,
		APIKey:  ep.APIKey,
		App:     axon.AppName(),
		Referer: strings.TrimSpace(os.Getenv("AXON_REFERER")),
	}
}

// NewModel constructs an OpenRouter-configured axon.Model, applying OpenRouter
// attribution headers, wire reasoning format, prompt cache keys, OpenRouter
// options, dynamic cost routing, and optional free-first variant resolution.
func (p *Plug) NewModel(b axon.ModelBuild) (axon.Model, error) {
	opts := cloneOptions(b.Model.Options)
	excludeReasoning := b.Model.ExcludeReasoning || boolOpt(opts, "exclude_reasoning")

	headers := http.Header{}
	SetAttribution(headers, axon.AppName(), strings.TrimSpace(os.Getenv("AXON_REFERER")))

	base := strings.TrimRight(b.Provider.BaseURL, "/")
	if base != "" && !strings.HasSuffix(base, "/v1") {
		base += "/v1"
	}

	limit := b.Model.Limit()
	client, err := axon.NewClient(axon.ClientConfig{
		Provider:         b.Provider,
		MaxTokens:        b.Model.MaxTokens,
		ContextLimit:     limit.Resolved(),
		Unlimited:        limit.Unlimited,
		ReasoningEffort:  b.Model.ReasoningEffort,
		ExcludeReasoning: excludeReasoning,
		Temperature:      b.Model.Temperature,
		RequestTimeout:   b.Model.RequestTimeout.Std(),
		IdleTimeout:      b.Model.IdleTimeout.Std(),
		Transport:        p.Transport,
		Headers:          headers,
		AcceptsImages: func() bool {
			if !IsEndpoint(base) {
				return false
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			return p.Vision.SupportsVision(ctx, base+"/models", b.Provider.Model)
		},
		TransformBody: func(ctx context.Context, req axon.Request, body map[string]any) {
			transformRequestBody(ctx, req, body, opts)
		},
	})
	if err != nil {
		return nil, err
	}

	var model axon.Model = client
	routingOff, maxCallUSD := parseRouting(b.Routing)
	if !routingOff && !b.PolicyActive && len(b.Provider.Extra) == 0 {
		if cr := NewCostRouter(b.Provider.BaseURL, b.Provider.APIKey, b.Provider.Model, maxCallUSD, nil); cr != nil {
			model = &routedModel{inner: client, router: cr}
		}
	}

	if b.PreferFree && !b.PolicyActive {
		if u, err := url.Parse(client.BaseURL()); err == nil && u.Scheme == "https" && strings.EqualFold(u.Hostname(), "openrouter.ai") && !strings.Contains(b.Provider.Model, ":") {
			return &freeFirstClient{
				paid:               client,
				paidModel:          model,
				catalogURL:         client.BaseURL() + "/models",
				catalogHTTP:        &http.Client{Timeout: 3 * time.Second},
				firstOutputTimeout: 8 * time.Second,
			}, nil
		}
	}

	return model, nil
}

type routedModel struct {
	inner  *axon.Client
	router *CostRouter
}

func (m *routedModel) Model() string        { return m.inner.Model() }
func (m *routedModel) ProviderName() string { return m.inner.ProviderName() }
func (m *routedModel) AcceptsImages() bool  { return m.inner.AcceptsImages() }

func (m *routedModel) Complete(ctx context.Context, req axon.Request) (*axon.Msg, error) {
	if tokens, err := axon.EstimateRequestTokens(m.inner.Model(), req); err == nil {
		providerJSON, note := m.router.Route(ctx, tokens, len(req.Tools) > 0)
		if len(providerJSON) > 0 {
			ctx = context.WithValue(ctx, routeCtxKey{}, providerJSON)
		}
		if note != "" && req.Stream.Route != nil {
			req.Stream.Route(m.inner.Model(), note)
		}
	}
	var cached int
	gotCached, report := req.Stream.Cached, req.Stream.Usage
	req.Stream.Cached = func(n int) {
		cached = n
		if gotCached != nil {
			gotCached(n)
		}
	}
	req.Stream.Usage = func(prompt, completion int, cost float64) {
		m.router.Observe(prompt, cached, completion)
		if report != nil {
			report(prompt, completion, cost)
		}
	}
	return m.inner.Complete(ctx, req)
}

func transformRequestBody(ctx context.Context, req axon.Request, body map[string]any, opts map[string]any) {
	// OpenRouter reads reasoning_details instead of reasoning_content.
	if msgs, ok := body["messages"].([]map[string]any); ok {
		for _, m := range msgs {
			if m["role"] != "assistant" {
				continue
			}
			text, ok := m["reasoning_content"].(string)
			if !ok || text == "" {
				continue
			}
			delete(m, "reasoning_content")
			m["reasoning_details"] = []map[string]any{{"type": "reasoning.text", "text": text}}
		}
	}

	if req.CacheKey != "" {
		body["prompt_cache_key"] = req.CacheKey
	}

	if _, hasProvider := body["provider"]; !hasProvider {
		if routed, ok := ctx.Value(routeCtxKey{}).(json.RawMessage); ok && len(routed) > 0 {
			body["provider"] = routed
		}
	}

	if boolOpt(opts, "web_search") {
		body["plugins"] = []map[string]any{{"id": "web"}}
	}
	if v := stringOpt(opts, "verbosity"); v != "" {
		body["verbosity"] = v
	}
	if boolOpt(opts, "middle_out") {
		body["transforms"] = []string{"middle-out"}
	}
	sortOpt := stringOpt(opts, "provider_sort")
	zdrOpt := boolOpt(opts, "provider_zdr")
	if sortOpt != "" || zdrOpt {
		prov := map[string]any{}
		switch existing := body["provider"].(type) {
		case map[string]any:
			for k, v := range existing {
				prov[k] = v
			}
		case json.RawMessage:
			_ = json.Unmarshal(existing, &prov)
		}
		if sortOpt != "" {
			prov["sort"] = sortOpt
		}
		if zdrOpt {
			prov["zdr"] = true
		}
		body["provider"] = prov
	}
}

func parseRouting(raw map[string]any) (off bool, maxCallUSD float64) {
	maxCallUSD = defaultMaxCallUSD
	if raw == nil {
		return false, maxCallUSD
	}
	if v, ok := raw["off"].(bool); ok {
		off = v
	}
	switch v := raw["max_call_usd"].(type) {
	case float64:
		if v > 0 {
			maxCallUSD = v
		}
	case int:
		if v > 0 {
			maxCallUSD = float64(v)
		}
	}
	return off, maxCallUSD
}

func cloneOptions(in map[string]any) map[string]any {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func boolOpt(opts map[string]any, key string) bool {
	v, _ := opts[key].(bool)
	return v
}

func stringOpt(opts map[string]any, key string) string {
	v, _ := opts[key].(string)
	return v
}
