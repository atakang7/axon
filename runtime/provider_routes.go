package axon

import (
	"fmt"
	"net/url"
	"sort"
	"strings"
)

// ---------------------------------------------------------------------------
// Using a Settings
// ---------------------------------------------------------------------------

// Provider resolves one endpoint and model into the value the client takes.
//
// It is the only place that turns configuration into a request target, so an
// unknown endpoint or model is caught here with a message naming what was
// available, rather than surfacing later as a 404 from a provider.
func (r Settings) Provider(endpoint, model string) (Provider, error) {
	e, ok := r.Providers[endpoint]
	if !ok {
		return Provider{}, fmt.Errorf("%w: no provider %q in the config (have: %s)",
			ErrUnknownProvider, endpoint, join(r.ProviderNames()))
	}

	if e.BaseURL == "" {
		return Provider{}, fmt.Errorf("%w: provider %q has no base_url", ErrInvalidConfig, endpoint)
	}

	if model == "" {
		return Provider{}, fmt.Errorf("%w: no model named for provider %q (have: %s)",
			ErrUnknownModel, endpoint, join(e.ModelNames()))
	}

	opts, ok := e.Models[model]
	// OpenRouter's own catalog is the list of valid models there; the config
	// does not have to repeat it for a model to be selectable.
	if !ok && !isOpenRouter(e.BaseURL) {
		return Provider{}, fmt.Errorf("%w: provider %q has no model %q (have: %s)",
			ErrUnknownModel, endpoint, model, join(e.ModelNames()))
	}

	p := Provider{
		Name:    endpoint,
		BaseURL: e.BaseURL,
		Model:   model,
		APIKey:  e.APIKey,
		Vision:  opts.Vision,
	}

	if r.Policy.Active() {
		if err := r.Policy.Check(model, opts.Route); err != nil {
			return Provider{}, err
		}
		if len(r.Policy.Providers) > 0 && !opts.Only {
			return Provider{}, fmt.Errorf("%w: route %q must be pinned (only: true)", ErrPolicy, opts.Route)
		}
	}

	if opts.Route != "" {
		p.Extra = routeJSON(opts.Route, opts.Only)
	}

	return p, nil
}

func isOpenRouter(baseURL string) bool {
	u, err := url.Parse(baseURL)
	return err == nil && strings.EqualFold(u.Hostname(), "openrouter.ai")
}

// WithRoute returns settings in which model on endpoint is routed to an
// OpenRouter provider first (route is a provider slug or tag such as
// "wafer/us"), falling back to others when it is unavailable. An empty route
// clears the preference. The receiver is not modified.
func (r Settings) WithRoute(endpoint, model, route string) Settings {
	e, ok := r.Providers[endpoint]
	if !ok {
		return r
	}
	providers := make(map[string]Endpoint, len(r.Providers))
	for k, v := range r.Providers {
		providers[k] = v
	}
	models := make(map[string]ModelOptions, len(e.Models)+1)
	for k, v := range e.Models {
		models[k] = v
	}
	opts := models[model]
	opts.Route = route
	models[model] = opts
	e.Models = models
	providers[endpoint] = e
	r.Providers = providers
	return r
}

// ProviderNames returns the configured endpoints in a stable order.
func (r Settings) ProviderNames() []string {
	names := make([]string, 0, len(r.Providers))
	for name := range r.Providers {
		names = append(names, name)
	}
	sort.Strings(names)

	return names
}

// NewClient builds the model client for one endpoint and model, with this
// these settings' request options already applied.
//
// This is the one call an embedder needs: config in, working Model out.
func (r Settings) NewClient(endpoint, model string) (Model, error) {
	c, err := r.newClient(endpoint, model)
	if err != nil {
		return nil, err
	}
	return r.Meter.Wrap(c), nil
}

// RoutingConfig steers which provider serves an OpenRouter model.
type RoutingConfig struct {
	// MaxCallUSD is the price a call is expected to stay under. The router
	// still picks the cheapest provider above it, and says so.
	MaxCallUSD float64 `yaml:"max_call_usd"`

	// Off leaves provider choice to OpenRouter.
	Off bool `yaml:"off"`
}

func (r Settings) newClient(endpoint, model string) (*Client, error) {
	p, err := r.Provider(endpoint, model)
	if err != nil {
		return nil, err
	}

	settings := r.WithDefaults()
	limit := settings.Model.Limit()

	c, err := NewClient(ClientConfig{
		Provider:         p,
		MaxTokens:        settings.Model.MaxTokens,
		ContextLimit:     limit.Resolved(),
		Unlimited:        limit.Unlimited,
		ReasoningEffort:  settings.Model.ReasoningEffort,
		ExcludeReasoning: settings.Model.ExcludeReasoning,
		WebSearch:        settings.Model.WebSearch,
		Verbosity:        settings.Model.Verbosity,
		Temperature:      settings.Model.Temperature,
		ProviderSort:     settings.Model.ProviderSort,
		ProviderZDR:      settings.Model.ProviderZDR,
		MiddleOut:        settings.Model.MiddleOut,
		RequestTimeout:   settings.Model.RequestTimeout.Std(),
		IdleTimeout:      settings.Model.IdleTimeout.Std(),
	})
	if err == nil && !settings.Routing.Off && !settings.Policy.Active() {
		c.router = newCostRouter(p.BaseURL, p.APIKey, p.Model, settings.Routing.MaxCallUSD)
	}
	return c, err
}

// routeJSON encodes an OpenRouter routing hint as the request's "provider"
// field. Hand-built rather than marshalled because the shape is one key and
// the escape rules for a provider name are the ordinary JSON string ones.
func routeJSON(route string, only bool) []byte {
	if only {
		return []byte(`{"only":[` + quoteJSON(route) + `],"allow_fallbacks":false}`)
	}
	return []byte(`{"order":[` + quoteJSON(route) + `],"allow_fallbacks":true}`)
}

func join(names []string) string {
	if len(names) == 0 {
		return "none configured"
	}

	out := ""
	for i, n := range names {
		if i > 0 {
			out += ", "
		}
		out += n
	}

	return out
}
