package persona

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The power goes out while a talk is written down, and one talk is very long.
// Neither takes the talks after it with it.
func TestTheTalkAfterACutOffLineIsRemembered(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "journal.jsonl"), []byte(`{"summary":"the wedding is in Ju`), 0o600); err != nil {
		t.Fatal(err)
	}
	j := LoadJournal(dir)
	for _, said := range []string{"we chose the blue logo", strings.Repeat("a long talk ", 60_000), "the invoice goes to Deniz"} {
		if err := j.Append(JournalEntry{Summary: said}); err != nil {
			t.Fatal(err)
		}
	}
	again := LoadJournal(dir)
	for _, q := range []string{"logo", "invoice"} {
		if hits := again.Search(q, 5); len(hits) != 1 {
			t.Errorf("%q: %d talks after a restart, want 1", q, len(hits))
		}
	}
}
