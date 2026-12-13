package axon

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestRunWatchMisses(t *testing.T) {
	var w runWatch
	w.reset()
	cmd := func(c string) json.RawMessage { b, _ := json.Marshal(map[string]string{"command": c}); return b }
	ok := "exit_code: 0\nok"
	w.observe("edit", json.RawMessage(`{"path":"a.go"}`), "", false, time.Millisecond)
	w.observe("bash", cmd("go test ./..."), ok, false, 25*time.Second)
	w.observe("bash", cmd("go test ./..."), ok, false, time.Second)
	for i := 0; i < 4; i++ {
		w.observe("read_file", json.RawMessage(`{"path":"a.go"}`), "x", false, time.Millisecond)
	}
	got := strings.Join(w.misses(), "\n")
	for _, want := range []string{"took over 5s", "re-ran a passing check 1", "kept going for 5 tool calls"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}

	w.reset()
	w.observe("edit", json.RawMessage(`{"path":"a.go"}`), "", false, time.Millisecond)
	w.observe("bash", cmd("go test ./..."), ok, false, 7*time.Second)
	if m := w.misses(); len(m) != 0 {
		t.Errorf("clean run with 7s go test reported misses: %v", m)
	}
}

func TestRunWatchLiveNoteOnce(t *testing.T) {
	var w runWatch
	w.reset()
	cmd, _ := json.Marshal(map[string]string{"command": "pytest"})
	w.observe("edit", json.RawMessage(`{}`), "", false, 0)
	w.observe("bash", cmd, "exit_code: 0", false, 0)
	notes := 0
	for i := 0; i < 8; i++ {
		w.observe("read_file", json.RawMessage(`{}`), "", false, 0)
		if w.liveNote() != "" {
			notes++
		}
	}
	if notes != 1 {
		t.Fatalf("notes = %d, want exactly 1", notes)
	}
}

func TestRunWatchBrotherDown(t *testing.T) {
	var w runWatch
	w.reset()
	w.observe("mentor__brother", json.RawMessage(`{}`), "# Brothers Responded", false, time.Second)
	if w.brotherDown() {
		t.Fatal("a good answer must not mark brother down")
	}
	w.observe("mentor__brother", json.RawMessage(`{}`), "mcp tool error: HARD FAIL: 0/1 strong reviews", false, time.Second)
	if !w.brotherDown() {
		t.Fatal("HARD FAIL must mark brother down")
	}
	w.reset()
	if w.brotherDown() {
		t.Fatal("reset must clear it")
	}
	w.observe(toolDelegate, json.RawMessage(`{"path":"a.go"}`), "brother did not answer (HARD FAIL)", true, time.Second)
	if !w.brotherDown() {
		t.Fatal("failed delegate_file must mark brother down")
	}
}
