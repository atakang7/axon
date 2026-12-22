package persona

import (
	"strings"
	"testing"
	"time"
)

func TestTheNewestWordAboutTheUserWinsOnEveryMachine(t *testing.T) {
	a, b := LoadDossier(t.TempDir()), LoadDossier(t.TempDir())
	swap := func() {
		x, _ := a.Take()
		y, _ := b.Take()
		if a.Merge("b", y) != nil || b.Merge("a", x) != nil {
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
