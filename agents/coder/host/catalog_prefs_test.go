package host

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/atakang7/axon/agents/coder/config"
	axon "github.com/atakang7/axon/runtime"
)

func TestSaveModelPrefsPreservesMode(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("APPDATA", tmp)

	dir := config.UserDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	prefsPath := filepath.Join(dir, "models.json")
	if err := os.WriteFile(prefsPath, []byte(`{"mode":"agile","model":"a/b"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	p := LoadModelPrefs()
	if p.Mode != "agile" {
		t.Fatalf("loadModelPrefs Mode = %q, want agile", p.Mode)
	}
	p.Favorites = []string{"a/b"}
	if err := SaveModelPrefs(p); err != nil {
		t.Fatalf("saveModelPrefs: %v", err)
	}
	if got := prefsMode(); got != "agile" {
		t.Fatalf("prefsMode after saveModelPrefs = %q, want agile (mode was wiped!)", got)
	}
}

func TestPriceAndSearchCatalogBounds(t *testing.T) {
	for _, bad := range []string{"NaN", "Inf", "-Inf", "-1", "abc", ""} {
		if got := price(bad); got != 0 {
			t.Errorf("price(%q) = %v, want 0", bad, got)
		}
	}
	if got := price("0.0025"); got != 0.0025 {
		t.Errorf("price(0.0025) = %v", got)
	}

	models := []CatalogModel{
		{ID: "b/two", Name: "Beta", Tools: true},
		{ID: "a/one", Name: "Alpha", Tools: true},
	}
	if got := SearchCatalog(models, "", []string{"b/two"}, -1); got != nil {
		t.Errorf("negative limit should return nil, got %v", got)
	}
	if got := SearchCatalog(models, "", []string{"b/two"}, 0); got != nil {
		t.Errorf("zero limit should return nil, got %v", got)
	}
	got := SearchCatalog(models, "", []string{"b/two"}, 2)
	if len(got) != 2 || got[0].ID != "b/two" {
		t.Errorf("favorites should sort first: %+v", got)
	}
}

func TestApplyModeResetsResultNote(t *testing.T) {
	cfg := config.Config{SystemPrompt: config.DefaultSystemPrompt}
	settings := axon.DefaultSettings()
	if err := applyMode(&cfg, &settings, modeAgile); err != nil {
		t.Fatal(err)
	}
	if modeResultNote == "" {
		t.Fatalf("expected agile modeResultNote to be set")
	}

	cfg2 := config.Config{SystemPrompt: config.DefaultSystemPrompt}
	settings2 := axon.DefaultSettings()
	if err := applyMode(&cfg2, &settings2, modeDefault); err != nil {
		t.Fatal(err)
	}
	if modeResultNote != "" {
		t.Fatalf("modeDefault must reset modeResultNote, got %q", modeResultNote)
	}
}
