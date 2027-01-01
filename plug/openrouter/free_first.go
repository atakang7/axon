package openrouter

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	axon "github.com/atakang7/axon/v2/runtime"
)

type freeFirstClient struct {
	paid               *axon.Client
	paidModel          axon.Model // routedModel or paid
	catalogURL         string
	catalogHTTP        *http.Client
	firstOutputTimeout time.Duration

	mu        sync.Mutex
	catalog   []catalogModel
	catalogOK bool
	fetchedAt time.Time
}

func (f *freeFirstClient) Model() string        { return f.paid.Model() }
func (f *freeFirstClient) ProviderName() string { return f.paid.ProviderName() }
func (f *freeFirstClient) AcceptsImages() bool  { return f.paid.AcceptsImages() }

// The catalog is ~770 KB and changes rarely; fetching it before every request
// would cost a download per model call.
const (
	catalogTTL = 10 * time.Minute
	failureTTL = time.Minute
)

type catalogModel struct {
	ID         string   `json:"id"`
	Canonical  string   `json:"canonical_slug"`
	Parameters []string `json:"supported_parameters"`
	// Pricing holds strings for each kind and other shapes besides them
	// (e.g. "overrides", a list), so values are decoded one by one.
	Pricing map[string]json.RawMessage `json:"pricing"`
}

func (m *catalogModel) price(kind string) (float64, bool, bool) {
	raw, ok := m.Pricing[kind]
	if !ok {
		return 0, false, false
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return 0, true, false
	}
	v, err := strconv.ParseFloat(s, 64)
	return v, true, err == nil
}

func (f *freeFirstClient) models(ctx context.Context) ([]catalogModel, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ttl := catalogTTL
	if !f.catalogOK {
		ttl = failureTTL
	}
	if !f.fetchedAt.IsZero() && time.Since(f.fetchedAt) < ttl {
		return f.catalog, f.catalogOK
	}
	f.catalog, f.catalogOK = f.fetchCatalog(ctx)
	f.fetchedAt = time.Now()
	return f.catalog, f.catalogOK
}

func (f *freeFirstClient) fetchCatalog(ctx context.Context) ([]catalogModel, bool) {
	lookupCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	r, err := http.NewRequestWithContext(lookupCtx, http.MethodGet, f.catalogURL, nil)
	if err != nil {
		return nil, false
	}
	r.Header.Set("Cache-Control", "no-cache")
	resp, err := f.catalogHTTP.Do(r)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, false
	}
	var catalog struct {
		Data []catalogModel `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&catalog); err != nil {
		return nil, false
	}
	return catalog.Data, true
}

func (f *freeFirstClient) Complete(ctx context.Context, req axon.Request) (*axon.Msg, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	free, reason := f.freeClient(ctx, req)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if free == nil {
		return f.paidComplete(ctx, req, reason)
	}
	if req.Stream.Route != nil {
		req.Stream.Route(free.Model(), "trying exact free variant")
	}
	freeCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	timer := time.AfterFunc(f.firstOutputTimeout, cancel)
	defer timer.Stop()
	r := req
	r.Stream = axon.Stream{
		Token:     func(string) { timer.Stop() },
		Reasoning: func(string) { timer.Stop() },
		ToolArgs:  func(string, string) { timer.Stop() },
		Usage:     req.Stream.Usage,
		Cached:    req.Stream.Cached,
	}
	msg, err := free.Complete(freeCtx, r)
	timer.Stop()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || axon.UnusableReply(msg) != "" {
		return f.paidComplete(ctx, req, "free variant unavailable, limited, or unusable")
	}
	if req.Stream.Reasoning != nil && msg.Reasoning != "" {
		req.Stream.Reasoning(msg.Reasoning)
	}
	if req.Stream.Token != nil && msg.Content != "" {
		req.Stream.Token(msg.Content)
	}
	if req.Stream.ToolArgs != nil {
		for _, tc := range msg.ToolCalls {
			req.Stream.ToolArgs(tc.Function.Name, tc.Function.Arguments)
		}
	}
	return msg, nil
}

func (f *freeFirstClient) paidComplete(ctx context.Context, req axon.Request, reason string) (*axon.Msg, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if req.Stream.Route != nil {
		req.Stream.Route(f.paid.Model(), reason)
	}
	if f.paidModel != nil {
		return f.paidModel.Complete(ctx, req)
	}
	return f.paid.Complete(ctx, req)
}

func (f *freeFirstClient) freeClient(ctx context.Context, req axon.Request) (*axon.Client, string) {
	data, ok := f.models(ctx)
	if !ok {
		return nil, "catalog unavailable"
	}
	var base, free *catalogModel
	for i := range data {
		m := &data[i]
		if m.ID == f.paid.Model() {
			base = m
		}
		if m.ID == f.paid.Model()+":free" {
			free = m
		}
	}
	if base == nil || free == nil {
		return nil, "no exact free variant in current catalog"
	}
	if base.Canonical != "" && free.Canonical != "" && base.Canonical != free.Canonical {
		return nil, "free variant resolves to a different model revision"
	}
	for _, kind := range []string{"prompt", "completion"} {
		if v, _, ok := free.price(kind); !ok || v != 0 {
			return nil, "free pricing not confirmed"
		}
	}
	if v, present, ok := free.price("request"); present && (!ok || v != 0) {
		return nil, "free request pricing not confirmed"
	}
	supported := map[string]bool{}
	for _, p := range free.Parameters {
		supported[p] = true
	}
	if len(req.Tools) > 0 && !supported["tools"] {
		return nil, "free variant lacks required tools"
	}
	if len(req.ResponseFormat) > 0 && !supported["response_format"] {
		return nil, "free variant lacks required response format"
	}
	cfg := f.paid.Config()
	cfg.Provider.Model = free.ID
	options := map[string]any{}
	if len(cfg.Provider.Extra) > 0 {
		if err := json.Unmarshal(cfg.Provider.Extra, &options); err != nil {
			return nil, "invalid routing options"
		}
	}
	if options == nil {
		return nil, "invalid routing options"
	}
	options["max_price"] = map[string]float64{"prompt": 0, "completion": 0, "request": 0}
	options["require_parameters"] = true
	cfg.Provider.Extra, _ = json.Marshal(options)
	cfg.HTTPClient = f.paid.HTTPClient()
	cfg.RequireCompleteStream = true
	client, err := axon.NewClient(cfg)
	if err != nil {
		return nil, fmt.Sprintf("free client unavailable: %v", err)
	}
	return client, ""
}
