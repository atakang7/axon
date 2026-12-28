package recall

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/settings"
)

// What a program that remembers things may count on, whatever happens to it.

func opened(t *testing.T, path string) *MemoryStore {
	t.Helper()
	m, err := OpenMemory(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// The power goes at any moment while a memory takes the place of an older one:
// one of the two is always still known.
func TestAMemoryBeingReplacedIsNeverLost(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.jsonl")
	m := opened(t, path)
	for _, text := range []string{"deploys go out on Friday", "nothing is ever sent after lunch"} {
		if _, err := m.Add(t.Context(), MemoryRecord{Kind: "taste", Key: "deploy", Text: text}); err != nil {
			t.Fatal(err)
		}
	}
	whole, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	first := strings.IndexByte(string(whole), '\n') + 1
	cut := filepath.Join(t.TempDir(), "cut.jsonl")
	for n := first; n <= len(whole); n++ {
		if err := os.WriteFile(cut, whole[:n], 0o600); err != nil {
			t.Fatal(err)
		}
		if known := opened(t, cut).Len(); known == 0 {
			t.Fatalf("cut after %d of %d bytes: nothing is known any more", n, len(whole))
		}
	}
	if known := opened(t, path).Len(); known != 1 {
		t.Fatalf("%d known, want only the newer one", known)
	}
}

// Many programs remember something at the same moment: all of it is known.
func TestProgramsRememberingAtOnceKeepEverything(t *testing.T) {
	const programs, each = 8, 40
	path := filepath.Join(t.TempDir(), "memory.jsonl")
	var all sync.WaitGroup
	for p := range programs {
		m := opened(t, path)
		all.Go(func() {
			for i := range each {
				if _, err := m.Add(t.Context(), MemoryRecord{Kind: "taste", Key: fmt.Sprintf("k%d-%d", p, i), Text: fmt.Sprintf("thing %d of program %d", i, p)}); err != nil {
					t.Error(err)
				}
			}
		})
	}
	all.Wait()
	if known := opened(t, path).Len(); known != programs*each {
		t.Fatalf("%d known, want %d", known, programs*each)
	}
}

// Only the user may read what is remembered, also in a file from before.
func TestWhatIsRememberedIsPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows keeps the user's folders private by itself")
	}
	dir := t.TempDir()
	path, cache := filepath.Join(dir, "memory.jsonl"), filepath.Join(dir, "cache.json")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	m := opened(t, path)
	if _, err := m.Add(t.Context(), MemoryRecord{Kind: "taste", Text: "tabs"}); err != nil {
		t.Fatal(err)
	}
	copied, err := RewriteMemory(path, m.Records())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := loadEpisodes(nil, cache); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{path, copied, cache} {
		if at, err := os.Stat(p); err != nil || at.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v, want it private", filepath.Base(p), at.Mode(), err)
		}
	}
}

// Two rewrites in the same second leave both older copies.
func TestAnOlderCopyIsNeverOverwritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.jsonl")
	m := opened(t, path)
	if _, err := m.Add(t.Context(), MemoryRecord{Kind: "taste", Text: "tabs"}); err != nil {
		t.Fatal(err)
	}
	first, err := RewriteMemory(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if second, err := RewriteMemory(path, nil); err != nil || second == first {
		t.Fatalf("both copies went to %s (%v)", second, err)
	}
	if known := opened(t, first).Len(); known != 1 {
		t.Fatalf("the first copy knows %d, want 1", known)
	}
}

// A talk that could not be read this once is read the next time.
func TestATalkThatWasBusyIsReadLater(t *testing.T) {
	dir := t.TempDir()
	talk, cache := filepath.Join(dir, "a.json"), filepath.Join(dir, "cache")
	if err := os.Mkdir(talk, 0o755); err != nil { // stands for a file that can't be read now
		t.Fatal(err)
	}
	if _, err := loadEpisodes([]string{dir}, cache); err != nil {
		t.Fatal(err)
	}
	kept, err := os.ReadFile(cache)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(kept), "a.json") {
		t.Fatalf("the failure is remembered as the talk: %s", kept)
	}
}

// Whatever the memory file holds, it opens, takes a new memory and keeps it.
func FuzzAnyMemoryFileStillRemembers(f *testing.F) {
	f.Add([]byte(`{"id":"M1","kind":"taste","text":"tabs","status":"active"}`+"\n"), "spaces")
	f.Add([]byte(`{"id":"M1","ki`), "İĞÜŞ ıii")
	f.Add([]byte("\xff\xfe\n\n{}\nnull\n[]"), "a\x00b")
	f.Fuzz(func(t *testing.T, file []byte, text string) {
		path := filepath.Join(t.TempDir(), "m.jsonl")
		if err := os.WriteFile(path, file, 0o600); err != nil {
			t.Fatal(err)
		}
		m, err := OpenMemory(path, nil)
		if err != nil {
			return
		}
		got, err := m.Add(t.Context(), MemoryRecord{Kind: "taste", Text: text})
		m.Search(t.Context(), text, "", 5)
		if err != nil {
			return
		}
		want, _ := json.Marshal(got)
		again := opened(t, path)
		if kept := again.recs[got.ID]; kept == nil {
			t.Fatalf("%s was not kept", want)
		}
		MigrateMemory(again.Records(), func(string) bool { return true })
	})
}

// Whatever is said about whatever projects, looking up what it means ends.
func FuzzAnyWordsAreLookedUp(f *testing.F) {
	root := f.TempDir()
	shop := filepath.Join(root, "work", "shop-api")
	for p, body := range map[string]string{
		filepath.Join(shop, "go.mod"):                     "module example.com/shop-api\n",
		filepath.Join(shop, "README.md"):                  "# Shop API\n\nSells things.\n",
		filepath.Join(root, "data", "sessions", "a.json"): `{"cwd":` + fmt.Sprintf("%q", shop) + `,"turn":4,"messages":[{"role":"user","content":"add a cart"}],"edits":[{"path":"cart.go"}]}`,
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			f.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			f.Fatal(err)
		}
	}
	w, err := BuildWorld(settings.WorldSettings{Roots: []string{filepath.Join(root, "work")}}, filepath.Join(root, "data"))
	if err != nil {
		f.Fatal(err)
	}
	f.Add("fix the cart in shop api", "")
	f.Add("ŞÖP ıİ <a>x</a> \xff", shop)
	f.Fuzz(func(t *testing.T, words, at string) {
		began := time.Now()
		(&Assembler{World: w}).Assemble(t.Context(), Turn{Message: words})
		w.Find(words)
		w.projectFor(at)
		cleanUserText(words)
		if took := time.Since(began); took > 5*time.Second {
			t.Fatalf("%d letters took %s", len(words), took)
		}
	})
}
