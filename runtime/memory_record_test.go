package axon

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func vec(xs ...float32) []float32 { return xs }

func TestMemoryRejectsInjectedContext(t *testing.T) {
	m, _ := OpenMemory(testMemory(filepath.Join(t.TempDir(), "m.jsonl")), nil)
	_, err := m.Add(context.Background(), MemoryRecord{Kind: "verdict", Source: "judge", Text: "PASSED: <AXON_MEMORY>\nold records\n</AXON_MEMORY> make a circle"})
	if err == nil {
		t.Fatal("stored a record quoting the injected memory block")
	}
	if _, err := m.Add(context.Background(), MemoryRecord{Kind: "rule", Text: "use <b>bold</b> sparingly in docs"}); err != nil {
		t.Fatalf("ordinary markup rejected: %v", err)
	}
}

func TestMemoryInferredNeedsTwoEpisodes(t *testing.T) {
	ctx := context.Background()
	m, _ := OpenMemory(testMemory(filepath.Join(t.TempDir(), "m.jsonl")), nil)
	a, _ := m.Add(ctx, MemoryRecord{Kind: "lesson", Key: "contract-first", Source: "brother", Text: "Lock acceptance criteria before building.", Episodes: []string{"session:1"}, Vector: vec(1, 0, 0)})
	if a.Status != "candidate" {
		t.Fatalf("one-episode inference status = %s, want candidate", a.Status)
	}
	if hits := m.Search(ctx, "acceptance criteria building", "", 5); len(hits) != 0 {
		t.Fatal("a candidate was served to the model")
	}
	// The same lesson in other words, from another session: one record, active.
	b, _ := m.Add(ctx, MemoryRecord{Kind: "lesson", Key: "contract-before-execution", Source: "brother", Text: "Agree measurable checks before implementing.", Episodes: []string{"session:2"}, Vector: vec(0.95, 0.31, 0)})
	if b.ID != a.ID || b.Status != "active" || len(b.Episodes) != 2 {
		t.Fatalf("paraphrase not merged and promoted: %+v", b)
	}
	// A different lesson stays separate.
	c, _ := m.Add(ctx, MemoryRecord{Kind: "lesson", Key: "real-browser", Source: "brother", Text: "Check rendering in a real browser.", Episodes: []string{"session:2"}, Vector: vec(0.6, 0, 0.8)})
	if c.ID == a.ID {
		t.Fatal("distinct lesson merged")
	}
	// The user's own words are active at once, and win the wording on merge.
	u, _ := m.Add(ctx, MemoryRecord{Kind: "taste", Key: "ui", Text: "Strong product design, decide without asking.", AppliesWhen: "UI or visual work", About: []string{"user"}})
	if u.Status != "active" || u.Scope != "global" {
		t.Fatalf("user record = %+v", u)
	}
}

func TestMemoryNames(t *testing.T) {
	ctx := context.Background()
	m, _ := OpenMemory(testMemory(filepath.Join(t.TempDir(), "m.jsonl")), nil)
	r, _ := m.Add(ctx, MemoryRecord{Kind: "name", Key: "stan", Forms: []string{"Stan", "standart"}, About: []string{"project:standard-ui"}, Quote: "hey stan colors are broken", Text: "Atakan calls standard-ui Stan."})
	if r.Scope != "project:standard-ui" || r.Status != "active" {
		t.Fatalf("name record = %+v", r)
	}
	// A model's guess at a name is a candidate, not a name yet.
	m.Add(ctx, MemoryRecord{Kind: "name", Key: "site", Source: "worker", Forms: []string{"my website"}, About: []string{"project:atakangul"}, Text: "probably the site", Episodes: []string{"s1"}})
	n := m.Names()
	if len(n["stan"]) != 1 || n["stan"][0].Entity != "project:standard-ui" || !n["stan"][0].User {
		t.Fatalf("names = %+v", n)
	}
	if len(n["my website"]) != 0 {
		t.Fatal("an unconfirmed guess became a name")
	}
}

func TestMigrateMemory(t *testing.T) {
	recs := []MemoryRecord{
		{ID: "M1", Kind: "verdict", Key: "run-1", Scope: "project:repo", Source: "judge", Status: "active", CreatedAt: 1000, Text: "PASSED: make a circle"},
		{ID: "M2", Kind: "rule", Key: "contract-first", Scope: "project:repo", Source: "brother", Status: "active", CreatedAt: 1010, Vector: vec(1, 0, 0), Text: "Lock criteria first."},
		{ID: "M3", Kind: "rule", Key: "only-once", Scope: "project:repo", Source: "brother", Status: "active", CreatedAt: 1011, Vector: vec(0, 1, 0), Text: "A lesson seen once."},
		{ID: "M4", Kind: "verdict", Key: "run-2", Scope: "project:repo", Source: "judge", Status: "active", CreatedAt: 2000, Text: "PASSED: <AXON_MEMORY>\nx\n</AXON_MEMORY> circle"},
		{ID: "M5", Kind: "rule", Key: "contract-before-execution", Scope: "project:repo", Source: "brother", Status: "active", CreatedAt: 2010, Vector: vec(0.9, 0.2, 0), Text: "Agree measurable checks before building."},
		{ID: "M6", Kind: "taste", Key: "ui", Scope: "project:standard-ui", Source: "user", Status: "active", CreatedAt: 3000, Text: "Strong design."},
	}
	out, log := MigrateMemory(recs, func(p string) bool { return p == "standard-ui" })
	by := map[string]MemoryRecord{}
	for _, r := range out {
		by[r.ID] = r
	}
	want := map[string]string{"M1": "active", "M2": "superseded", "M3": "candidate", "M4": "rejected", "M5": "active", "M6": "active"}
	for id, st := range want {
		if by[id].Status != st {
			t.Errorf("%s status = %s, want %s", id, by[id].Status, st)
		}
	}
	if by["M1"].Scope != "task:run-1" || by["M5"].Scope != "global" || by["M6"].Scope != "project:standard-ui" {
		t.Errorf("scopes = %s %s %s", by["M1"].Scope, by["M5"].Scope, by["M6"].Scope)
	}
	if len(by["M5"].Episodes) != 2 || by["M6"].Episodes != nil || by["M6"].About[0] != "project:standard-ui" {
		t.Errorf("episodes/about = %v %v %v", by["M5"].Episodes, by["M6"].Episodes, by["M6"].About)
	}
	if len(log) == 0 {
		t.Error("no report")
	}
}

// TestMigrateRealMemory runs the migration on a copy of the real store when
// there is one, and checks the v1 problems are gone. It never writes the
// real file.
func TestMigrateRealMemory(t *testing.T) {
	f, err := os.Open(realMemoryPath())
	if err != nil {
		t.Skip("no real memory store")
	}
	defer f.Close()
	last := map[string]MemoryRecord{}
	var order []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		var r MemoryRecord
		if json.Unmarshal(sc.Bytes(), &r) == nil && r.ID != "" {
			if _, ok := last[r.ID]; !ok {
				order = append(order, r.ID)
			}
			last[r.ID] = r
		}
	}
	var recs []MemoryRecord
	for _, id := range order {
		recs = append(recs, last[id])
	}
	out, log := MigrateMemory(recs, func(string) bool { return false })
	for _, c := range log {
		t.Logf("%s %s", c.ID, c.What)
	}
	keys := map[string]bool{}
	for _, r := range out {
		if r.Status == "active" && quotesInjected(r.Text) {
			t.Errorf("%s still quotes injected context", r.ID)
		}
		if r.Status == "active" && r.Scope == "project:repo" {
			t.Errorf("%s still scoped to the bench fixture", r.ID)
		}
		if r.Status == "active" && strings.HasPrefix(r.Key, "contract-") {
			if keys["contract"] {
				t.Errorf("contract lesson still duplicated: %s", r.Key)
			}
			keys["contract"] = true
		}
	}
}
