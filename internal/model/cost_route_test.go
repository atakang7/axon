package model

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/plug/openrouter"
)

const routeFixture = `{"data":{"endpoints":[
 {"tag":"pricey/fp8","pricing":{"prompt":"0.0000001","completion":"0.0000005","input_cache_read":"0.00000001"},"context_length":1000000,"supported_parameters":["tools"],"uptime_last_30m":100},
 {"tag":"cheap/fp4","pricing":{"prompt":"0.00000005","completion":"0.0000003","input_cache_read":"0.000000003"},"context_length":1000000,"supported_parameters":["tools"],"uptime_last_30m":100},
 {"tag":"down/fp4","pricing":{"prompt":"0.00000001","completion":"0.0000001","input_cache_read":"0.000000001"},"context_length":1000000,"supported_parameters":["tools"],"uptime_last_30m":40},
 {"tag":"notools","pricing":{"prompt":"0.00000001","completion":"0.0000001"},"context_length":1000000,"supported_parameters":[],"uptime_last_30m":100}
]}}`

func testRouter(t *testing.T, maxUSD float64) *openrouter.CostRouter {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/models/x/y/endpoints") {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(routeFixture))
	}))
	t.Cleanup(srv.Close)
	r := openrouter.NewCostRouter("https://openrouter.ai/api", "", "x/y", maxUSD, nil)
	r.URL = srv.URL + "/v1/models/x/y/endpoints"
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
	body, note := r.Route(context.Background(), 20000, true)
	if got := routeOrder(t, body); len(got) != 2 || got[0] != "cheap/fp4" {
		t.Fatalf("order = %v", got)
	}
	if !strings.Contains(note, "cheap/fp4") || strings.Contains(note, "over") {
		t.Fatalf("note = %q", note)
	}
	if _, again := r.Route(context.Background(), 20000, true); again != "" {
		t.Fatalf("unchanged choice repeated its note: %q", again)
	}
}

func TestCostRouterSaysWhenOverCap(t *testing.T) {
	r := testRouter(t, 0.0000001)
	_, note := r.Route(context.Background(), 20000, true)
	if !strings.Contains(note, "over the") {
		t.Fatalf("note = %q", note)
	}
}

func TestCostRouterLeavesWarmProviderWhenFarPricier(t *testing.T) {
	r := testRouter(t, 0)
	r.Route(context.Background(), 1000, true)
	// Observe 100% cache hit and tiny completions; pricey cache read is 3.3x cheap's,
	// well outside the sticky margin.
	for range 10 {
		r.Observe(1000, 1000, 1)
	}
	body, _ := r.Route(context.Background(), 1000, true)
	if got := routeOrder(t, body); got[0] != "cheap/fp4" {
		t.Fatalf("order = %v", got)
	}
}

func TestCostRouterSkipsNonOpenRouterAndVariants(t *testing.T) {
	if openrouter.NewCostRouter("https://api.example.com", "", "x/y", 0, nil) != nil {
		t.Fatal("router on a non-OpenRouter endpoint")
	}
	if openrouter.NewCostRouter("https://openrouter.ai/api", "", "x/y:free", 0, nil) != nil {
		t.Fatal("router on a :free variant")
	}
}

func TestCostRouterLearnsCacheRatio(t *testing.T) {
	r := testRouter(t, 0)
	for range 20 {
		r.Observe(1000, 0, 100)
	}
	cache, out := r.LearnedStats()
	if cache > 0.01 || out > 101 {
		t.Fatalf("cache=%v out=%v", cache, out)
	}
}
