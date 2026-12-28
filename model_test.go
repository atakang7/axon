package axon

import (
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/internal/llm"
	"github.com/atakang7/axon/v2/internal/model"
)

func TestTheModelIsToldWhetherItSees(t *testing.T) {
	for sees, want := range map[bool]string{true: "You can see images", false: "You cannot see images"} {
		c, err := NewClient(ClientConfig{Provider: Provider{BaseURL: "https://example.com/v1", Model: "m", APIKey: "k", Vision: &sees}})
		if err != nil {
			t.Fatal(err)
		}
		if card := selfCard(c); !strings.Contains(card, want) {
			t.Errorf("sees=%v: %q", sees, card)
		}
	}
}

// resetMeter lets a test start without what others taught about token sizes.
func resetMeter(t *testing.T) {
	old := model.Meter
	model.Meter = llm.NewTokenEstimator()
	t.Cleanup(func() { model.Meter = old })
}

func TestFreeFirstStaysOutOfOtherServices(t *testing.T) {
	for _, pair := range [][2]string{{"https://openrouter.ai/api/v1", "vendor/model:free"}, {"https://example.com/v1", "vendor/model"}} {
		s := DefaultSettings()
		s.Providers = map[string]Endpoint{"p": {BaseURL: pair[0], Models: map[string]ModelOptions{pair[1]: {}}}}
		m, err := s.NewFreeFirstClient("p", pair[1])
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := m.(*Client); !ok {
			t.Fatalf("%v: unexpected wrapper", pair)
		}
	}
}
