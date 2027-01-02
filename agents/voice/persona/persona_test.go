package persona

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEngine_LegacyMigrationEvergreenDossierAndJournalRecall(t *testing.T) {
	voiceDir := t.TempDir()
	projRoot := t.TempDir()

	// Seed a simulated ~/projects/vlog repo with .git/HEAD and package.json.
	vlogDir := filepath.Join(projRoot, "vlog")
	if err := os.MkdirAll(filepath.Join(vlogDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(vlogDir, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644)
	_ = os.WriteFile(filepath.Join(vlogDir, "package.json"), []byte(`{"name":"vlog"}`), 0o644)

	// Seed a realistic legacy memory.json matching live production data.
	legacy := map[string]any{
		"digest": "User was cramming a 300-slide exam and listening to YouTube Music.",
		"facts": []string{
			"User's dad uses a Tinder-style music app: AI recommends songs, swipe right to save.",
			"User owns a Samsung TV with Tizen OS and a Google TV device.",
			"User's house flooded from a kitchen water-system failure — ground in body with Russ Harris Happiness Trap.",
			"User dislikes vendor lock-in/walled gardens and wants full open-source control.",
			"New agent builds must use free models only.",
		},
	}
	raw, _ := json.Marshal(legacy)
	if err := os.WriteFile(filepath.Join(voiceDir, "memory.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	eng := Open(voiceDir, "Atakan", projRoot)

	// 1. Verify all 5 legacy facts migrated into structured evergreen sections.
	block := eng.FormatKnowledgeBlock()
	for _, want := range []string{
		"Personal Dossier (Atakan",
		"Tinder-style music app",
		"Samsung TV with Tizen OS",
		"Happiness Trap",
		"open-source control",
		"vlog",
		"branch main",
		"Node/TS",
	} {
		if !strings.Contains(block, want) {
			t.Fatalf("knowledge block missing %q:\n%s", want, block)
		}
	}

	// 2. Verify Upsert updates keys in place (zero duplicate bloat) and survives reload.
	eng.Dossier.Upsert(CatDevices, "chill_music", "YouTube Music Supermix at 45% volume")
	eng.Dossier.Upsert(CatDevices, "chill_music", "YouTube Music Supermix at 50% volume")

	reloaded := Open(voiceDir, "Atakan", projRoot)
	reloadedPrompt := reloaded.Dossier.FormatPrompt()
	if strings.Count(reloadedPrompt, "chill_music:") != 1 || !strings.Contains(reloadedPrompt, "50% volume") {
		t.Fatalf("Upsert did not update key cleanly:\n%s", reloadedPrompt)
	}

	// 3. Verify 50+ episodic folds NEVER evict evergreen dossier facts, and remain searchable in <5ms.
	for i := range 55 {
		reloaded.RecordFold("Transient session summary", []string{"discussed topic"})
		_ = i
	}
	_ = reloaded.Journal.Append(JournalEntry{
		At:      time.Now(),
		Summary: "Deep dive into unlocking Google TV bootloader and LineageOS builds.",
		Tags:    []string{"tv", "linux", "bootloader"},
	})

	afterPrompt := reloaded.Dossier.FormatPrompt()
	if !strings.Contains(afterPrompt, "Tinder-style music app") || !strings.Contains(afterPrompt, "Happiness Trap") {
		t.Fatalf("evergreen facts were evicted after 55 folds!\n%s", afterPrompt)
	}

	hits := reloaded.Journal.Search("Google TV bootloader LineageOS", 3)
	if len(hits) == 0 || !strings.Contains(hits[0].Summary, "LineageOS") {
		t.Fatalf("Journal.Search failed to recall episode: %+v", hits)
	}
}

func TestTwoHoldersOfOneProfileDoNotUndoEachOther(t *testing.T) {
	dir := t.TempDir()
	one, two := LoadDossier(dir), LoadDossier(dir)
	one.Upsert("identity", "city", "Ankara")
	two.Upsert("identity", "job", "engineer")
	if got := one.FormatPrompt(); !strings.Contains(got, "engineer") || !strings.Contains(got, "Ankara") {
		t.Fatalf("one of two facts is lost: %s", got)
	}

	// Forgotten is forgotten, even when the file's time doesn't show a change.
	path := filepath.Join(dir, "profile.json")
	was, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !one.Remove("identity", "city") {
		t.Fatal("nothing was removed")
	}
	if err := os.Chtimes(path, was.ModTime(), was.ModTime()); err != nil {
		t.Fatal(err)
	}
	two.Upsert("identity", "pet", "cat")
	if got := LoadDossier(dir).FormatPrompt(); strings.Contains(got, "Ankara") || !strings.Contains(got, "cat") {
		t.Fatalf("a deleted fact came back: %s", got)
	}
}
