package openrouter

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/plug/internal/netx"
)

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func jsonResp(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Status:     http.StatusText(status),
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
	}
}

func TestIsEndpoint(t *testing.T) {
	if !IsEndpoint("https://openrouter.ai/api/v1") {
		t.Fatal("expected openrouter.ai to match")
	}
	if IsEndpoint("https://api.openai.com/v1") {
		t.Fatal("expected openai.com not to match")
	}
}

func TestSetAttribution(t *testing.T) {
	h := http.Header{}
	SetAttribution(h, "cli", "")
	if got := h.Get("HTTP-Referer"); got != DefaultReferer {
		t.Fatalf("HTTP-Referer = %q, want %q", got, DefaultReferer)
	}
	if got := h.Get("X-Title"); got != "axon:cli" {
		t.Fatalf("X-Title = %q, want axon:cli", got)
	}
}

func TestVisionCache(t *testing.T) {
	calls := 0
	vc := &VisionCache{
		Client: netx.NewClient(netx.Options{
			Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				return jsonResp(http.StatusOK, `{"data":[{"id":"openai/gpt-4o","architecture":{"input_modalities":["text","image"]}},{"id":"meta/llama","architecture":{"input_modalities":["text"]}}]}`), nil
			}),
		}),
	}
	if !vc.SupportsVision(context.Background(), "https://openrouter.ai/api/v1/models", "openai/gpt-4o:free") {
		t.Fatal("expected base model vision match")
	}
	if vc.SupportsVision(context.Background(), "https://openrouter.ai/api/v1/models", "meta/llama") {
		t.Fatal("expected text-only model to return false")
	}
	if calls != 1 {
		t.Fatalf("catalog fetched %d times, want 1 (cached)", calls)
	}
}

func TestCostRouterSelectsCheapestAndWarnsOverCap(t *testing.T) {
	hc := netx.NewClient(netx.Options{
		Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
			return jsonResp(http.StatusOK, `{"data":{"endpoints":[
				{"tag":"expensive","pricing":{"prompt":"0.000010","completion":"0.000020","input_cache_read":"0.000005"},"context_length":128000,"supported_parameters":["tools"],"uptime_last_30m":99.5},
				{"tag":"cheap","pricing":{"prompt":"0.000001","completion":"0.000002","input_cache_read":"0.0000001"},"context_length":128000,"supported_parameters":["tools"],"uptime_last_30m":99.0}
			]}}`), nil
		}),
	})
	cr := NewCostRouter("https://openrouter.ai/api/v1", "sk-test", "openai/gpt-4o", 0.0001, hc)
	if cr == nil {
		t.Fatal("expected non-nil CostRouter")
	}
	raw, note := cr.Route(context.Background(), 10000, true)
	var body struct {
		Order []string `json:"order"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("unmarshal route: %v", err)
	}
	if len(body.Order) == 0 || body.Order[0] != "cheap" {
		t.Fatalf("order = %v, want cheap first", body.Order)
	}
	if !strings.Contains(note, "over the $0.0001 cap") {
		t.Fatalf("note = %q, want cap warning", note)
	}
}

func TestEmbedderOne(t *testing.T) {
	e := &Embedder{
		APIKey: "sk-test",
		HTTP: netx.NewClient(netx.Options{
			Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
				if r.Header.Get("X-Title") != "axon:axon" {
					t.Errorf("X-Title = %q", r.Header.Get("X-Title"))
				}
				return jsonResp(http.StatusOK, `{"data":[{"embedding":[0.1,0.2,0.3]}]}`), nil
			}),
		}),
	}
	vec, err := e.One(context.Background(), "hello")
	if err != nil {
		t.Fatalf("One: %v", err)
	}
	if len(vec) != 3 || vec[0] != 0.1 {
		t.Fatalf("vec = %v", vec)
	}
}
