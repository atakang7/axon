package axon

import (
	"context"
	"encoding/json"

	"github.com/atakang7/axon/v2/plug/openrouter"
)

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
