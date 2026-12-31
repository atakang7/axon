package axon

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type testCatalogPlug struct {
	name     string
	host     string
	controls []ModelControl
	onBuild  func(ModelBuild)
}

func (p testCatalogPlug) Name() string { return p.name }

func (p testCatalogPlug) Matches(endpointName string, ep Endpoint) bool {
	return endpointName == p.name || (p.host != "" && strings.Contains(strings.ToLower(ep.BaseURL), strings.ToLower(p.host)))
}

func (p testCatalogPlug) AllowsUnlistedModels() bool { return true }

func (p testCatalogPlug) Controls() []ModelControl { return p.controls }

func (p testCatalogPlug) ValidateOption(key string, value any) error {
	return ValidateControlValue(p.controls, key, value)
}

func (p testCatalogPlug) NewModel(b ModelBuild) (Model, error) {
	if p.onBuild != nil {
		p.onBuild(b)
	}
	limit := b.Model.Limit()
	return NewClient(ClientConfig{
		Provider:         b.Provider,
		MaxTokens:        b.Model.MaxTokens,
		ContextLimit:     limit.Resolved(),
		Unlimited:        limit.Unlimited,
		ReasoningEffort:  b.Model.ReasoningEffort,
		ExcludeReasoning: b.Model.ExcludeReasoning,
		Temperature:      b.Model.Temperature,
		RequestTimeout:   b.Model.RequestTimeout.Std(),
		IdleTimeout:      b.Model.IdleTimeout.Std(),
		TransformBody: func(_ context.Context, _ Request, body map[string]any) {
			for k, v := range b.Model.Options {
				body[k] = v
			}
		},
	})
}

func (p testCatalogPlug) NewEmbedder(ep Endpoint) TextEmbedder {
	if ep.APIKey == "" {
		return nil
	}
	return &Embedder{BaseURL: strings.TrimRight(ep.BaseURL, "/"), APIKey: ep.APIKey, Model: "test-embed", Dims: 2}
}

func TestAcceptsImagesAndSelfCard(t *testing.T) {
	vTrue, vFalse := true, false

	cTrue := &Client{cfg: ClientConfig{Provider: Provider{Model: "m", Vision: &vTrue}}, baseURL: "https://example.com/v1"}
	if !cTrue.AcceptsImages() {
		t.Fatalf("explicit Vision=true should accept images")
	}
	if card := cTrue.selfCard(); !strings.Contains(card, "You can see images") {
		t.Fatalf("selfCard(vision=true) = %q", card)
	}

	cFalse := &Client{cfg: ClientConfig{Provider: Provider{Model: "m", Vision: &vFalse}}, baseURL: "https://example.com/v1"}
	if cFalse.AcceptsImages() {
		t.Fatalf("explicit Vision=false should not accept images")
	}
	if card := cFalse.selfCard(); !strings.Contains(card, "You cannot see images") {
		t.Fatalf("selfCard(vision=false) = %q", card)
	}

	cPlugVision := &Client{cfg: ClientConfig{Provider: Provider{Model: "m"}, AcceptsImages: func() bool { return true }}, baseURL: "https://example.com/v1"}
	if !cPlugVision.AcceptsImages() {
		t.Fatalf("plug AcceptsImages hook should be consulted when Vision is nil")
	}

	cOther := &Client{cfg: ClientConfig{Provider: Provider{Model: "m"}}, baseURL: "https://api.example.com/v1"}
	if cOther.AcceptsImages() {
		t.Fatalf("unknown model with no plug hook should default to text-only")
	}
}

func TestModelPlugOpaqueOptionsReachRequestWithoutRuntimeKnowingThem(t *testing.T) {
	var captured []byte
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		captured, _ = io.ReadAll(r.Body)
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader("data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")),
		}, nil
	})
	plug := testCatalogPlug{
		name: "custom",
		host: "custom.example",
		controls: []ModelControl{
			{Key: "magic_button", Kind: ControlBool, Label: "Magic button", Command: "/magic"},
		},
	}

	cfg, env := workspace(t, `
providers:
  custom:
    base_url: https://custom.example/v1
    api_key: ${KEY}
    models:
      m1:
model:
  magic_button: true
`, "KEY=secret\n")

	settings, err := LoadFrom(cfg, env)
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	settings.ModelPlugs = []ModelPlug{plug}

	if got := settings.ModelControls("custom"); len(got) != 1 || got[0].Key != "magic_button" {
		t.Fatalf("ModelControls = %+v", got)
	}
	if err := plug.ValidateOption("magic_button", true); err != nil {
		t.Fatalf("ValidateOption valid: %v", err)
	}
	if err := plug.ValidateOption("magic_button", "nope"); err == nil {
		t.Fatal("ValidateOption accepted wrong type")
	}

	m, err := settings.NewClient("custom", "m1")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	m.(*Client).http = &http.Client{Transport: rt}
	if _, err := m.Complete(context.Background(), Request{Messages: []Msg{{Role: "user", Content: "hi"}}}); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(captured, &body); err != nil {
		t.Fatal(err)
	}
	if body["magic_button"] != true {
		t.Fatalf("opaque plug option did not reach request body: %s", captured)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
