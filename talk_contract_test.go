package axon

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func talkSays(s *Session, words string) bool {
	for _, m := range s.Messages {
		if strings.Contains(m.Content, words) {
			return true
		}
	}
	return false
}

// Two windows on one talk: what was said in either is still there.
func TestTwoWindowsOnOneTalkKeepBothWords(t *testing.T) {
	p := filepath.Join(t.TempDir(), "talk.json")
	first := LoadOrCreateSessionAt(p)
	first.Append(Msg{Role: "user", Content: "how it began"})
	if err := first.Save(); err != nil {
		t.Fatal(err)
	}
	second := LoadOrCreateSessionAt(p)
	first.Append(Msg{Role: "user", Content: "said in the first window"})
	second.Append(Msg{Role: "user", Content: "said in the second window"})
	for _, s := range []*Session{first, second, first} {
		if err := s.Save(); err != nil {
			t.Fatal(err)
		}
	}
	files, _ := filepath.Glob(filepath.Join(filepath.Dir(p), "*.json"))
	for _, words := range []string{"how it began", "said in the first window", "said in the second window"} {
		found := false
		for _, f := range files {
			found = found || talkSays(LoadOrCreateSessionAt(f), words)
		}
		if !found {
			t.Errorf("%q is lost", words)
		}
	}
}

// Every damaged file is kept, however quickly they follow each other.
func TestEveryDamagedTalkIsKept(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "talk.json")
	for i := range 5 {
		if err := os.WriteFile(p, fmt.Appendf(nil, `{"messages":[{"content":"damaged %d`, i), 0o600); err != nil {
			t.Fatal(err)
		}
		LoadOrCreateSessionAt(p)
	}
	files, _ := filepath.Glob(p + ".corrupt.*")
	if len(files) != 5 {
		t.Errorf("%d of 5 damaged talks kept", len(files))
	}
}

// A file that reads as JSON but holds no talk still gives a usable one.
func TestATalkAlwaysHasAName(t *testing.T) {
	for _, body := range []string{"null", "{}", `{"messages":null}`, `{"id":"","messages":[{"role":"user","content":"hi"}]}`} {
		p := filepath.Join(t.TempDir(), "talk.json")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if s := LoadOrCreateSessionAt(p); s.ID == "" {
			t.Errorf("%s: the talk has no id", body)
		}
	}
}

// A picture sent without words is a request like any other.
func TestAPictureWithoutWordsIsARequest(t *testing.T) {
	s := LoadOrCreateSessionAt(filepath.Join(t.TempDir(), "talk.json"))
	s.Append(Msg{Role: "user", Content: "", Images: []string{"/pics/cat.png"}})
	s.Append(Msg{Role: "assistant", Content: "a cat"})
	s.Append(Msg{Role: "user", Content: "and its colour?"})
	if s.Messages[0].ID == "" {
		t.Error("the picture has no id")
	}
	for _, r := range closedRuns(s) {
		s.foldRun(r)
	}
	seen := false
	for _, m := range s.ContextMessages(-1) {
		seen = seen || strings.Contains(m.Content, "/pics/cat.png")
	}
	if !seen {
		t.Error("the picture is gone from the talk")
	}
}

// Two blocks never share an id, whatever the file says.
func TestNoTwoMessagesShareAnID(t *testing.T) {
	p := filepath.Join(t.TempDir(), "talk.json")
	body := `{"id":"1","messages":[{"role":"user","content":"a","id":"m1"},{"role":"assistant","content":"b","id":"m1"},{"role":"user","content":"c"}]}`
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, m := range LoadOrCreateSessionAt(p).Messages {
		if seen[m.ID] {
			t.Errorf("%s is used twice", m.ID)
		}
		seen[m.ID] = true
	}
}

// Eight windows saying things at once in one talk: every word is on disk.
func TestManyWindowsSavingAtOnceKeepEveryWord(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "talk.json")
	first := LoadOrCreateSessionAt(p)
	first.Append(Msg{Role: "user", Content: "start"})
	if err := first.Save(); err != nil {
		t.Fatal(err)
	}
	var windows []*Session
	for range 8 {
		windows = append(windows, LoadOrCreateSessionAt(p))
	}
	var wg sync.WaitGroup
	for w, s := range windows {
		wg.Go(func() {
			for i := range 20 {
				s.Append(Msg{Role: "user", Content: fmt.Sprintf("word-%d-%d.", w, i)})
				if err := s.Save(); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	var all strings.Builder
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	for _, f := range files {
		data, _ := os.ReadFile(f)
		all.Write(data)
	}
	for w := range 8 {
		for i := range 20 {
			if word := fmt.Sprintf("word-%d-%d.", w, i); !strings.Contains(all.String(), word) {
				t.Errorf("%s is lost", word)
			}
		}
	}
	if len(files) != 8 {
		t.Errorf("%d files for 8 windows", len(files))
	}
}

// A window that only opened the talk does not split it.
func TestAWindowThatOnlyLookedDoesNotSplitTheTalk(t *testing.T) {
	p := filepath.Join(t.TempDir(), "talk.json")
	a := LoadOrCreateSessionAt(p)
	a.Append(Msg{Role: "user", Content: "start"})
	if err := a.Save(); err != nil {
		t.Fatal(err)
	}
	b := LoadOrCreateSessionAt(p)
	if err := b.Save(); err != nil {
		t.Fatal(err)
	}
	a.Append(Msg{Role: "user", Content: "more"})
	if err := a.Save(); err != nil || a.Path() != p {
		t.Errorf("err %v, the talk went to %s", err, a.Path())
	}
}

// Killed at any moment of a save, the file is the old talk or the new one.
func TestATalkCutOffWhileSavingIsWhole(t *testing.T) {
	if p := os.Getenv("AXON_TEST_TALK"); p != "" {
		s := LoadOrCreateSessionAt(p)
		for i := 0; ; i++ {
			s.Append(Msg{Role: "user", Content: strings.Repeat("x", 20000)})
			if len(s.Messages) > 60 {
				s.Reset()
			}
			_ = s.Save()
		}
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "talk.json")
	for round := range 12 {
		cmd := exec.Command(os.Args[0], "-test.run=^TestATalkCutOffWhileSavingIsWhole$")
		cmd.Env = append(os.Environ(), "AXON_TEST_TALK="+p)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
			if _, err := os.Stat(p); err == nil {
				break
			}
		}
		time.Sleep(time.Duration(20+7*round) * time.Millisecond)
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if !json.Valid(data) {
			t.Fatalf("round %d: half a talk, %d bytes", round, len(data))
		}
	}
	if kept, _ := filepath.Glob(filepath.Join(dir, "*.corrupt.*")); len(kept) > 0 {
		t.Errorf("damaged: %v", kept)
	}
}

// Whatever is folded, every word the user said is still shown to the model.
func TestFoldingKeepsEveryWordOfTheUser(t *testing.T) {
	s := LoadOrCreateSessionAt(filepath.Join(t.TempDir(), "talk.json"))
	for i := range 40 {
		s.Append(Msg{Role: "user", Content: fmt.Sprintf("wish-%d. %s", i, strings.Repeat("because ", i*40))})
		s.Append(Msg{Role: "assistant", Content: strings.Repeat("done ", 300)})
	}
	for _, r := range closedRuns(s) {
		s.foldRun(r)
	}
	var shown strings.Builder
	for _, m := range s.ContextMessages(-1) {
		shown.WriteString(m.Content + "\n")
	}
	for _, m := range s.Messages {
		if m.Role == "user" && !strings.Contains(shown.String(), m.Content) {
			t.Errorf("%.20s is not shown whole", m.Content)
		}
	}
}

// Any bytes as a talk: it opens, can be gone on with, saved and opened again,
// and what was in the file is still somewhere.
func FuzzAnyTalkFileOpens(f *testing.F) {
	for _, body := range []string{"null", "{", `{"messages":[{"role":"user","content":"hi","id":"m1"}],"runs":{"m1":null}}`,
		`{"id":"1","messages":[{"role":"tool","tool_call_id":"x"},{"role":"assistant","tool_calls":[{"id":"x","function":{"name":"read","arguments":"{"}}]}],"next_block_id":-5,"goals":{"m1":null},"trims":{"":null}}`} {
		f.Add([]byte(body))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		dir := t.TempDir()
		p := filepath.Join(dir, "talk.json")
		if err := os.WriteFile(p, body, 0o600); err != nil {
			t.Fatal(err)
		}
		s := LoadOrCreateSessionAt(p)
		before := len(s.Messages)
		s.Append(Msg{Role: "user", Content: "one more"})
		for _, r := range closedRuns(s) {
			s.foldRun(r)
		}
		_ = s.ContextMessages(2)
		_, _ = s.todoLines(), s.TaskBlock()
		if err := s.Save(); err != nil {
			t.Fatal(err)
		}
		if again := LoadOrCreateSessionAt(p); len(again.Messages) != before+1 {
			t.Fatalf("%d messages came back of %d", len(again.Messages), before+1)
		}
		if !json.Valid(body) {
			if kept, _ := filepath.Glob(filepath.Join(dir, "*.corrupt.*")); len(kept) != 1 {
				t.Fatal("the damaged file is gone")
			}
		}
	})
}
