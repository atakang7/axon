package axon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const routeFixture = `{"data":{"endpoints":[
 {"tag":"pricey/fp8","pricing":{"prompt":"0.0000001","completion":"0.0000005","input_cache_read":"0.00000001"},"context_length":1000000,"supported_parameters":["tools"],"uptime_last_30m":100},
 {"tag":"cheap/fp4","pricing":{"prompt":"0.00000005","completion":"0.0000003","input_cache_read":"0.000000003"},"context_length":1000000,"supported_parameters":["tools"],"uptime_last_30m":100},
 {"tag":"down/fp4","pricing":{"prompt":"0.00000001","completion":"0.0000001","input_cache_read":"0.000000001"},"context_length":1000000,"supported_parameters":["tools"],"uptime_last_30m":40},
 {"tag":"notools","pricing":{"prompt":"0.00000001","completion":"0.0000001"},"context_length":1000000,"supported_parameters":[],"uptime_last_30m":100}
]}}`

func testRouter(t *testing.T, maxUSD float64) *costRouter {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/models/x/y/endpoints") {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(routeFixture))
	}))
	t.Cleanup(srv.Close)
	r := newCostRouter("https://openrouter.ai/api", "", "x/y", maxUSD)
	r.url = srv.URL + "/v1/models/x/y/endpoints"
	return r
}

func routeOrder(t *testing.T, body json.RawMessage) []string {
	t.Helper()
	var p struct {
		Order []string `json:"order"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		t.Fatal(err)
	}
	return p.Order
}

func TestCostRouterPicksCheapestHealthyToolProvider(t *testing.T) {
	r := testRouter(t, 0.002)
	body, note := r.route(context.Background(), 20000, true)
	if got := routeOrder(t, body); len(got) != 2 || got[0] != "cheap/fp4" {
		t.Fatalf("order = %v", got)
	}
	if !strings.Contains(note, "cheap/fp4") || strings.Contains(note, "over") {
		t.Fatalf("note = %q", note)
	}
	if _, again := r.route(context.Background(), 20000, true); again != "" {
		t.Fatalf("unchanged choice repeated its note: %q", again)
	}
}

func TestCostRouterSaysWhenOverCap(t *testing.T) {
	r := testRouter(t, 0.0000001)
	_, note := r.route(context.Background(), 20000, true)
	if !strings.Contains(note, "over the") {
		t.Fatalf("note = %q", note)
	}
}

func TestCostRouterLeavesWarmProviderWhenFarPricier(t *testing.T) {
	r := testRouter(t, 0)
	r.route(context.Background(), 1000, true)
	// Observe 100% cache hit and tiny completions; pricey cache read is 3.3x cheap's,
	// well outside the sticky margin.
	for range 10 {
		r.observe(1000, 1000, 1)
	}
	body, _ := r.route(context.Background(), 1000, true)
	if got := routeOrder(t, body); got[0] != "cheap/fp4" {
		t.Fatalf("order = %v", got)
	}
}

func TestCostRouterSkipsNonOpenRouterAndVariants(t *testing.T) {
	if newCostRouter("https://api.example.com", "", "x/y", 0) != nil {
		t.Fatal("router on a non-OpenRouter endpoint")
	}
	if newCostRouter("https://openrouter.ai/api", "", "x/y:free", 0) != nil {
		t.Fatal("router on a :free variant")
	}
}

func TestCostRouterLearnsCacheRatio(t *testing.T) {
	r := testRouter(t, 0)
	for range 20 {
		r.observe(1000, 0, 100)
	}
	cache, out := r.inner.LearnedStats()
	if cache > 0.01 || out > 101 {
		t.Fatalf("cache=%v out=%v", cache, out)
	}
}

func TestAcceptsImagesAndSelfCard(t *testing.T) {
	vTrue, vFalse := true, false

	cTrue := &Client{cfg: ClientConfig{Provider: Provider{Model: "m", Vision: &vTrue}}, baseURL: "https://example.com/v1"}
	if !cTrue.acceptsImages() {
		t.Fatalf("explicit Vision=true should accept images")
	}
	if card := cTrue.selfCard(); !strings.Contains(card, "You can see images") {
		t.Fatalf("selfCard(vision=true) = %q", card)
	}

	cFalse := &Client{cfg: ClientConfig{Provider: Provider{Model: "m", Vision: &vFalse}}, baseURL: "https://openrouter.ai/api/v1"}
	if cFalse.acceptsImages() {
		t.Fatalf("explicit Vision=false should not accept images")
	}
	if card := cFalse.selfCard(); !strings.Contains(card, "You cannot see images") {
		t.Fatalf("selfCard(vision=false) = %q", card)
	}

	cOther := &Client{cfg: ClientConfig{Provider: Provider{Model: "m"}}, baseURL: "https://api.openai.com/v1"}
	if cOther.acceptsImages() {
		t.Fatalf("unknown non-OpenRouter model should default to text-only")
	}
}

func TestOpenRouterVisionCachingAndRetryOnError(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if n == 1 {
			http.Error(w, "temporary failure", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[
			{"id":"openai/gpt-4o","architecture":{"input_modalities":["text","image"]}},
			{"id":"deepseek/deepseek-r1","architecture":{"input_modalities":["text"]}}
		]}`))
	}))
	defer srv.Close()

	// First call fails -> nil, NOT cached
	if got := openRouterVision(srv.URL); got != nil {
		t.Fatalf("first failed fetch returned %v, want nil", got)
	}
	// Second call succeeds -> cached
	got := openRouterVision(srv.URL)
	if !got["openai/gpt-4o"] || got["deepseek/deepseek-r1"] {
		t.Fatalf("unexpected vision map: %+v", got)
	}
	// Third call hits cache -> no additional HTTP request
	_ = openRouterVision(srv.URL)
	if hits.Load() != 2 {
		t.Fatalf("expected 2 HTTP hits (1 fail + 1 cached), got %d", hits.Load())
	}
}
