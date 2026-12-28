package model

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/atakang7/axon/v2/plug/openrouter"
)

func TestAcceptsImages(t *testing.T) {
	vTrue, vFalse := true, false

	cTrue := &Client{cfg: ClientConfig{Provider: Provider{Model: "m", Vision: &vTrue}}, baseURL: "https://example.com/v1"}
	if !cTrue.AcceptsImages() {
		t.Fatalf("explicit Vision=true should accept images")
	}

	cFalse := &Client{cfg: ClientConfig{Provider: Provider{Model: "m", Vision: &vFalse}}, baseURL: "https://openrouter.ai/api/v1"}
	if cFalse.AcceptsImages() {
		t.Fatalf("explicit Vision=false should not accept images")
	}

	cOther := &Client{cfg: ClientConfig{Provider: Provider{Model: "m"}}, baseURL: "https://api.openai.com/v1"}
	if cOther.AcceptsImages() {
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

	var cache openrouter.VisionCache
	// First call fails -> nil, NOT cached
	if got := cache.Catalog(t.Context(), srv.URL); got != nil {
		t.Fatalf("first failed fetch returned %v, want nil", got)
	}
	// Second call succeeds -> cached
	got := cache.Catalog(t.Context(), srv.URL)
	if !got["openai/gpt-4o"] || got["deepseek/deepseek-r1"] {
		t.Fatalf("unexpected vision map: %+v", got)
	}
	// Third call hits cache -> no additional HTTP request
	_ = cache.Catalog(t.Context(), srv.URL)
	if hits.Load() != 2 {
		t.Fatalf("expected 2 HTTP hits (1 fail + 1 cached), got %d", hits.Load())
	}
}
