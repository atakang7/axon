package openrouter

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	axon "github.com/atakang7/axon/v2/runtime"
)

func TestIsEndpointCaseAndPort(t *testing.T) {
	for _, u := range []string{
		"https://openrouter.ai/api/v1",
		"https://OPENROUTER.AI/api/v1",
		"https://openrouter.ai:443/api/v1",
	} {
		if !IsEndpoint(u) {
			t.Errorf("IsEndpoint(%q) = false, want true", u)
		}
	}
	for _, u := range []string{
		"https://api.openai.com/v1",
		"https://notopenrouter.ai/api/v1",
		"://bad-url",
	} {
		if IsEndpoint(u) {
			t.Errorf("IsEndpoint(%q) = true, want false", u)
		}
	}
}

func TestVisionCacheRetriesOnError(t *testing.T) {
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

	var vc VisionCache
	if got := vc.Catalog(context.Background(), srv.URL); got != nil {
		t.Fatalf("first failed fetch returned %v, want nil", got)
	}
	got := vc.Catalog(context.Background(), srv.URL)
	if !got["openai/gpt-4o"] || got["deepseek/deepseek-r1"] {
		t.Fatalf("unexpected vision map: %+v", got)
	}
	_ = vc.Catalog(context.Background(), srv.URL)
	if hits.Load() != 2 {
		t.Fatalf("expected 2 HTTP hits (1 fail + 1 cached), got %d", hits.Load())
	}
}

func TestCostRouterBehavior(t *testing.T) {
	const routeFixture = `{"data":{"endpoints":[
 {"tag":"pricey/fp8","pricing":{"prompt":"0.0000001","completion":"0.0000005","input_cache_read":"0.00000001"},"context_length":1000000,"supported_parameters":["tools"],"uptime_last_30m":100},
 {"tag":"cheap/fp4","pricing":{"prompt":"0.00000005","completion":"0.0000003","input_cache_read":"0.000000003"},"context_length":1000000,"supported_parameters":["tools"],"uptime_last_30m":100},
 {"tag":"down/fp4","pricing":{"prompt":"0.00000001","completion":"0.0000001","input_cache_read":"0.000000001"},"context_length":1000000,"supported_parameters":["tools"],"uptime_last_30m":40},
 {"tag":"notools","pricing":{"prompt":"0.00000001","completion":"0.0000001"},"context_length":1000000,"supported_parameters":[],"uptime_last_30m":100}
]}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(routeFixture))
	}))
	defer srv.Close()

	if NewCostRouter("https://api.example.com", "", "x/y", 0, srv.Client()) != nil {
		t.Fatal("router on a non-OpenRouter endpoint")
	}
	if NewCostRouter("https://openrouter.ai/api", "", "x/y:free", 0, srv.Client()) != nil {
		t.Fatal("router on a :free variant")
	}

	r := NewCostRouter("https://openrouter.ai/api", "", "x/y", 0.002, srv.Client())
	r.URL = srv.URL + "/v1/models/x/y/endpoints"
	body, note := r.Route(context.Background(), 20000, true)
	var p struct {
		Order []string `json:"order"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Order) != 2 || p.Order[0] != "cheap/fp4" {
		t.Fatalf("order = %v", p.Order)
	}
	if !strings.Contains(note, "cheap/fp4") || strings.Contains(note, "over") {
		t.Fatalf("note = %q", note)
	}
	if _, again := r.Route(context.Background(), 20000, true); again != "" {
		t.Fatalf("unchanged choice repeated its note: %q", again)
	}
	for range 20 {
		r.Observe(1000, 0, 100)
	}
	cache, out := r.LearnedStats()
	if cache > 0.01 || out > 101 {
		t.Fatalf("cache=%v out=%v", cache, out)
	}
}

// TestPlugRequestsMatchBaseline verifies that every OpenRouter button and wire
// quirk produces the exact same JSON request body and attribution headers that
// OpenRouter received before decoupling from the runtime.
func TestPlugRequestsMatchBaseline(t *testing.T) {
	temp := 0.2
	vFalse := false
	cases := []struct {
		name     string
		route    string
		only     bool
		effort   string
		temp     *float64
		opts     map[string]any
		req      axon.Request
		wantBody string
	}{
		{
			name:     "baseline",
			wantBody: `{"max_tokens":24576,"messages":[{"content":"hi","role":"user"}],"model":"vendor/model","stream":true,"stream_options":{"include_usage":true}}`,
		},
		{
			name:     "web_search",
			opts:     map[string]any{"web_search": true},
			wantBody: `{"max_tokens":24576,"messages":[{"content":"hi","role":"user"}],"model":"vendor/model","plugins":[{"id":"web"}],"stream":true,"stream_options":{"include_usage":true}}`,
		},
		{
			name:     "exclude_reasoning",
			opts:     map[string]any{"exclude_reasoning": true},
			wantBody: `{"include_reasoning":false,"max_tokens":24576,"messages":[{"content":"hi","role":"user"}],"model":"vendor/model","reasoning":{"exclude":true},"stream":true,"stream_options":{"include_usage":true}}`,
		},
		{
			name:     "verbosity_high",
			opts:     map[string]any{"verbosity": "high"},
			wantBody: `{"max_tokens":24576,"messages":[{"content":"hi","role":"user"}],"model":"vendor/model","stream":true,"stream_options":{"include_usage":true},"verbosity":"high"}`,
		},
		{
			name:     "provider_sort_price",
			opts:     map[string]any{"provider_sort": "price"},
			wantBody: `{"max_tokens":24576,"messages":[{"content":"hi","role":"user"}],"model":"vendor/model","provider":{"sort":"price"},"stream":true,"stream_options":{"include_usage":true}}`,
		},
		{
			name:     "provider_zdr",
			opts:     map[string]any{"provider_zdr": true},
			wantBody: `{"max_tokens":24576,"messages":[{"content":"hi","role":"user"}],"model":"vendor/model","provider":{"zdr":true},"stream":true,"stream_options":{"include_usage":true}}`,
		},
		{
			name:     "middle_out",
			opts:     map[string]any{"middle_out": true},
			wantBody: `{"max_tokens":24576,"messages":[{"content":"hi","role":"user"}],"model":"vendor/model","stream":true,"stream_options":{"include_usage":true},"transforms":["middle-out"]}`,
		},
		{
			name:     "reasoning_effort_high",
			effort:   "high",
			wantBody: `{"max_tokens":24576,"messages":[{"content":"hi","role":"user"}],"model":"vendor/model","reasoning":{"effort":"high"},"stream":true,"stream_options":{"include_usage":true}}`,
		},
		{
			name:     "temperature_0_2",
			temp:     &temp,
			wantBody: `{"max_tokens":24576,"messages":[{"content":"hi","role":"user"}],"model":"vendor/model","stream":true,"stream_options":{"include_usage":true},"temperature":0.2}`,
		},
		{
			name:     "route_order",
			route:    "wafer/us",
			wantBody: `{"max_tokens":24576,"messages":[{"content":"hi","role":"user"}],"model":"vendor/model","provider":{"allow_fallbacks":true,"order":["wafer/us"]},"stream":true,"stream_options":{"include_usage":true}}`,
		},
		{
			name:     "route_only",
			route:    "wafer/us",
			only:     true,
			wantBody: `{"max_tokens":24576,"messages":[{"content":"hi","role":"user"}],"model":"vendor/model","provider":{"allow_fallbacks":false,"only":["wafer/us"]},"stream":true,"stream_options":{"include_usage":true}}`,
		},
		{
			name:     "route_merged_with_sort_zdr",
			route:    "wafer/us",
			opts:     map[string]any{"provider_sort": "throughput", "provider_zdr": true},
			wantBody: `{"max_tokens":24576,"messages":[{"content":"hi","role":"user"}],"model":"vendor/model","provider":{"allow_fallbacks":true,"order":["wafer/us"],"sort":"throughput","zdr":true},"stream":true,"stream_options":{"include_usage":true}}`,
		},
		{
			name: "reasoning_replay_and_cache_key",
			req: axon.Request{
				CacheKey: "sess-123",
				Messages: []axon.Msg{
					{Role: "user", Content: "solve"},
					{Role: "assistant", Reasoning: "step 1", ToolCalls: []axon.ToolCall{{ID: "c1", Type: "function"}}},
					{Role: "tool", ToolCallID: "c1", Content: "ok"},
				},
			},
			wantBody: `{"max_tokens":24576,"messages":[{"content":"solve","role":"user"},{"reasoning":"step 1","reasoning_details":[{"text":"step 1","type":"reasoning.text"}],"role":"assistant","tool_calls":[{"function":{"arguments":"","name":""},"id":"c1","type":"function"}]},{"content":"ok","role":"tool","tool_call_id":"c1"}],"model":"vendor/model","prompt_cache_key":"sess-123","stream":true,"stream_options":{"include_usage":true}}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotBody []byte
			var gotHeaders http.Header
			plug := &Plug{
				Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
					gotBody, _ = io.ReadAll(r.Body)
					gotHeaders = r.Header.Clone()
					return &http.Response{
						StatusCode: 200,
						Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
						Body:       io.NopCloser(strings.NewReader("data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")),
					}, nil
				}),
			}
			s := axon.DefaultSettings()
			s.ModelPlugs = []axon.ModelPlug{plug}
			s.Routing = map[string]any{"off": true}
			s.Model.ReasoningEffort = tc.effort
			s.Model.Temperature = tc.temp
			s.Model.Options = tc.opts
			s.Providers = map[string]axon.Endpoint{
				"openrouter": {
					BaseURL: "https://openrouter.ai/api/v1",
					APIKey:  "sk-test",
					Models: map[string]axon.ModelOptions{
						"vendor/model": {Route: tc.route, Only: tc.only, Vision: &vFalse},
					},
				},
			}
			m, err := s.NewClient("openrouter", "vendor/model")
			if err != nil {
				t.Fatalf("NewClient: %v", err)
			}
			req := tc.req
			if len(req.Messages) == 0 {
				req.Messages = []axon.Msg{{Role: "user", Content: "hi"}}
			}
			if _, err := m.Complete(context.Background(), req); err != nil {
				t.Fatalf("Complete: %v", err)
			}
			if gotHeaders.Get("HTTP-Referer") != DefaultReferer {
				t.Errorf("HTTP-Referer = %q, want %q", gotHeaders.Get("HTTP-Referer"), DefaultReferer)
			}
			if !strings.HasPrefix(gotHeaders.Get("X-Title"), "axon:") {
				t.Errorf("X-Title = %q, want axon: prefix", gotHeaders.Get("X-Title"))
			}
			var got, want any
			if err := json.Unmarshal(gotBody, &got); err != nil {
				t.Fatalf("unmarshal got: %v", err)
			}
			if err := json.Unmarshal([]byte(tc.wantBody), &want); err != nil {
				t.Fatalf("unmarshal want: %v", err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("request body mismatch:\n got: %s\nwant: %s", gotBody, tc.wantBody)
			}
		})
	}
}

func TestPlugEmbedderResolution(t *testing.T) {
	e := axon.NewEmbedder(axon.Settings{
		Providers: map[string]axon.Endpoint{"openrouter": {APIKey: "k"}},
	})
	if e == nil {
		t.Fatal("expected embedder for openrouter provider")
	}
	orEmb, ok := e.(*Embedder)
	if !ok || orEmb.BaseURL != DefaultBaseURL {
		t.Fatalf("embedder = %#v", e)
	}
}

func TestManifestOpenRouterButtonsValidatedAndForwarded(t *testing.T) {
	settings := axon.DefaultSettings()
	settings.Providers = map[string]axon.Endpoint{
		"openrouter": {
			BaseURL: DefaultBaseURL,
			APIKey:  "test-key",
			Models:  map[string]axon.ModelOptions{"openai/gpt-4o": {}},
		},
	}

	goodYAML := []byte("kind: agent\nname: web-helper\ninstructions: Answer briefly.\nmodel:\n  use: openrouter\n  model: openai/gpt-4o\n  web_search: on\n  provider_zdr: off\n  provider_sort: price\n")
	m, err := axon.ParseManifest(goodYAML, "axon.yaml", nil, "")
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	if err := axon.ValidateManifest(m, axon.ManifestOptions{Settings: settings}); err != nil {
		t.Fatalf("ValidateManifest: %v", err)
	}
	if m.Model.Options["web_search"] != true {
		t.Fatalf("web_search = %#v, want true", m.Model.Options["web_search"])
	}
	if m.Model.Options["provider_zdr"] != false {
		t.Fatalf("provider_zdr = %#v, want false", m.Model.Options["provider_zdr"])
	}
	if m.Model.Options["provider_sort"] != "price" {
		t.Fatalf("provider_sort = %#v, want price", m.Model.Options["provider_sort"])
	}

	badYAML := []byte("kind: agent\nname: bad-or\ninstructions: Answer briefly.\nmodel:\n  use: openrouter\n  model: openai/gpt-4o\n  bogus_openrouter_flag: on\n")
	badM, err := axon.ParseManifest(badYAML, "axon.yaml", nil, "")
	if err != nil {
		t.Fatalf("ParseManifest bad: %v", err)
	}
	err = axon.ValidateManifest(badM, axon.ManifestOptions{Settings: settings})
	if err == nil || !strings.Contains(err.Error(), "line 7") || !strings.Contains(err.Error(), "bogus_openrouter_flag") {
		t.Fatalf("expected line 7 error for bogus_openrouter_flag, got: %v", err)
	}
}
