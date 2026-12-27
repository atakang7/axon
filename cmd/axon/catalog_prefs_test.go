package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/atakang7/axon/v2"
	"github.com/atakang7/axon/v2/internal/config"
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

	p := loadModelPrefs()
	if p.Mode != "agile" {
		t.Fatalf("loadModelPrefs Mode = %q, want agile", p.Mode)
	}
	p.Favorites = []string{"a/b"}
	if err := saveModelPrefs(p); err != nil {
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

	models := []catalogModel{
		{ID: "b/two", Name: "Beta", Tools: true},
		{ID: "a/one", Name: "Alpha", Tools: true},
	}
	if got := searchCatalog(models, "", []string{"b/two"}, -1); got != nil {
		t.Errorf("negative limit should return nil, got %v", got)
	}
	if got := searchCatalog(models, "", []string{"b/two"}, 0); got != nil {
		t.Errorf("zero limit should return nil, got %v", got)
	}
	got := searchCatalog(models, "", []string{"b/two"}, 2)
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

// One slip in a hand edit used to pass for "no choices yet", and the next
// change then wrote over every favourite and provider the user had chosen.
func TestAChangeKeepsChoicesThatCantBeRead(t *testing.T) {
	newCLIEnv(t)
	path := prefsPath()
	mine := `{"favorites":["a/b","c/d"],"routes":{"a/b":"fast"},}`
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(mine), 0o644); err != nil {
		t.Fatal(err)
	}

	p := loadModelPrefs()
	p.setFavorite("e/f", true)
	if err := saveModelPrefs(p); err != nil {
		t.Fatal(err)
	}

	if kept, err := os.ReadFile(path + ".damaged"); err != nil || string(kept) != mine {
		t.Fatalf("the old choices: %q, %v", kept, err)
	}
	if now := loadModelPrefs().Favorites; len(now) != 1 || now[0] != "e/f" {
		t.Fatalf("the new choice: %v", now)
	}
}
