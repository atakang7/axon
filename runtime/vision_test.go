package axon

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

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
