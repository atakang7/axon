package bridge

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/atakang7/axon/v2/coder/config"
	"github.com/atakang7/axon/v2/coder/host"
	axon "github.com/atakang7/axon/v2/runtime"
)

func TestHistoryOfUTF8SafeTruncation(t *testing.T) {
	// Multi-byte Turkish characters crossing the 16 KiB boundary
	content := strings.Repeat("ş", (historyResultLimit/2)+50)
	s := &axon.Session{
		Cwd:   ".",
		Title: "utf8",
		Messages: []axon.Msg{
			{Role: "system", Content: "sys prompt"},
			{Role: "user", Content: "hi"},
			{Role: "tool", Content: content},
		},
	}
	h := historyOf(s)
	msgs := h["messages"].([]axon.Msg)
	if len(msgs) != 2 {
		t.Fatalf("expected 2 non-system messages, got %d", len(msgs))
	}
	if !utf8.ValidString(msgs[1].Content) {
		t.Fatalf("historyOf produced invalid UTF-8 after truncation")
	}
	if !strings.HasSuffix(msgs[1].Content, "\n[...]") {
		t.Fatalf("expected truncation marker")
	}
}

func TestEditorBridgeCommandRollbackOnFailure(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("APPDATA", tmp)

	b := &editorBridge{
		cfg: config.Config{
			Provider:  "openrouter",
			ModelName: "good-model",
		},
		settings: axon.Settings{
			Providers: map[string]axon.Endpoint{
				"openrouter": {BaseURL: "https://openrouter.ai/api/v1", APIKey: "k"},
			},
		}.WithDefaults(),
		prefs: host.ModelPrefs{
			Provider:        "openrouter",
			Model:           "good-model",
			Route:           "orig-route",
			Routes:          map[string]string{"good-model": "orig-route"},
			ReasoningEffort: "medium",
		},
	}
	if err := host.SaveModelPrefs(b.prefs); err != nil {
		t.Fatal(err)
	}

	// select_model with unknown provider must fail AND leave prefs unchanged
	err := b.command(editorRequest{Type: "select_model", Provider: "no-such-provider", Model: "bad"})
	if err == nil {
		t.Fatalf("expected error for unknown provider")
	}
	if b.prefs.Provider != "openrouter" || b.prefs.Model != "good-model" || b.prefs.Route != "orig-route" {
		t.Fatalf("select_model failure mutated prefs: %+v", b.prefs)
	}

	// Invalid reasoning effort must fail without mutating prefs or settings
	err = b.command(editorRequest{Type: "set_reasoning_effort", ReasoningEffort: "invalid-level"})
	if err == nil {
		t.Fatalf("expected error for invalid reasoning effort")
	}
	if b.prefs.ReasoningEffort != "medium" {
		t.Fatalf("invalid reasoning effort mutated prefs: %q", b.prefs.ReasoningEffort)
	}
}
