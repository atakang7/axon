package persona

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/stream"
)

func testDossier(t *testing.T) *UserDossier {
	dir := t.TempDir()
	return LoadDossier(stream.Open(filepath.Join(dir, "stream")), dir)
}

// An update keeps what the user said, and what they had it forget stays gone.
func TestAnOlderDossierIsBroughtAlong(t *testing.T) {
	dir := t.TempDir()
	known := stream.Open(filepath.Join(dir, "stream"))
	old := `{"user_name":"Ada","migrated":true,"sections":{"identity":[{"key":"city","value":"Izmir","updated_at":"2026-12-01T10:00:00Z"},{"key":"job","value":"baker","updated_at":"2026-12-01T10:00:00Z"}]}}`
	for name, data := range map[string]string{"profile.json": old, "memory.json": `{"facts":["never brought in twice"]}`} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	d := LoadDossier(known, dir)
	d.GuessName("root")
	if s := d.FormatPrompt(); !strings.Contains(s, "Ada") || !strings.Contains(s, "Izmir") || !strings.Contains(s, "baker") || strings.Contains(s, "twice") {
		t.Fatalf("it knows %s", s)
	}
	if err := d.Remove(CatIdentity, "city"); err != nil {
		t.Fatal(err)
	}
	if s := LoadDossier(known, dir).FormatPrompt(); strings.Contains(s, "Izmir") || !strings.Contains(s, "baker") {
		t.Errorf("after a restart it knows %s", s)
	}
}

func TestTheNewestWordAboutTheUserWinsOnEveryMachine(t *testing.T) {
	a, b := testDossier(t), testDossier(t)
	swap := func() {
		x, _ := a.known.Take()
		y, _ := b.known.Take()
		if a.known.Merge("b", y) != nil || b.known.Merge("a", x) != nil {
			t.Fatal("no merge")
		}
	}
	a.Upsert(CatPeople, "sister", "Ada")
	a.Upsert(CatIdentity, "city", "Izmir")
	swap()
	time.Sleep(2 * time.Millisecond)
	b.Upsert(CatIdentity, "city", "Ankara")
	a.Remove(CatPeople, "sister")
	swap()
	swap()
	for _, d := range []*UserDossier{a, b} {
		if s := d.FormatPrompt(); !strings.Contains(s, "Ankara") || strings.Contains(s, "Izmir") || strings.Contains(s, "Ada") {
			t.Errorf("it knows %s", s)
		}
	}
	time.Sleep(2 * time.Millisecond)
	b.Upsert(CatPeople, "sister", "Ada, again")
	swap()
	if !strings.Contains(a.FormatPrompt(), "again") {
		t.Error("what was forgotten once can never be learned again")
	}
}
