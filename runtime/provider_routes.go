package axon

import (
	"fmt"
	"sort"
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
	plug := r.ModelPlug(endpoint)
	if !ok && (plug == nil || !plug.AllowsUnlistedModels()) {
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

// WithRoute returns settings in which model on endpoint prefers route (a
// serving provider slug or tag), falling back to others when it is unavailable.
// An empty route clears the preference. The receiver is not modified.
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

// WithPickedRoute is WithRoute for a route a person picked: it serves the model
// and nobody else does. Sent as a mere preference, the router was seen to pass
// the pick over.
func (r Settings) WithPickedRoute(endpoint, model, route string) Settings {
	r = r.WithRoute(endpoint, model, route)
	if e, ok := r.Providers[endpoint]; ok && route != "" {
		opts := e.Models[model]
		opts.Only = true
		e.Models[model] = opts // WithRoute's own copy
	}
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

// NewClient builds the model client for one endpoint and model, with these
// settings' request options already applied.
//
// This is the one call an embedder needs: config in, working Model out.
func (r Settings) NewClient(endpoint, model string) (Model, error) {
	return r.NewModel(endpoint, model, false)
}

// NewModel builds the model client for one endpoint and model. When preferFree
// is true, a matching model plug may try a free sibling variant first if its
// catalog offers one and policy allows it.
func (r Settings) NewModel(endpoint, model string, preferFree bool) (Model, error) {
	p, err := r.Provider(endpoint, model)
	if err != nil {
		return nil, err
	}

	settings := r.WithDefaults()
	if plug := settings.ModelPlug(endpoint); plug != nil {
		m, err := plug.NewModel(ModelBuild{
			EndpointName: endpoint,
			Endpoint:     settings.Providers[endpoint],
			Provider:     p,
			Model:        settings.Model,
			PolicyActive: settings.Policy.Active(),
			Routing:      settings.Routing,
			PreferFree:   preferFree,
		})
		if err != nil {
			return nil, err
		}
		return r.Meter.Wrap(m), nil
	}

	limit := settings.Model.Limit()
	c, err := NewClient(ClientConfig{
		Provider:         p,
		MaxTokens:        settings.Model.MaxTokens,
		ContextLimit:     limit.Resolved(),
		Unlimited:        limit.Unlimited,
		ReasoningEffort:  settings.Model.ReasoningEffort,
		ExcludeReasoning: settings.Model.ExcludeReasoning,
		Temperature:      settings.Model.Temperature,
		RequestTimeout:   settings.Model.RequestTimeout.Std(),
		IdleTimeout:      settings.Model.IdleTimeout.Std(),
	})
	if err != nil {
		return nil, err
	}
	return r.Meter.Wrap(c), nil
}

// routeJSON encodes a routing hint as the request's "provider" field.
// Hand-built rather than marshalled because the shape is one key and the
// escape rules for a provider name are the ordinary JSON string ones.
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
