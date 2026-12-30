package axon

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func lastID(s *Session) string { return s.Messages[len(s.Messages)-1].ID }

func msgByID(s *Session, id string) Msg {
	for _, m := range s.Messages {
		if m.ID == id {
			return m
		}
	}
	return Msg{}
}

func TestDefaultToolsAreTheStandardSetAndExcludable(t *testing.T) {
	cfg := baseConfig(t)
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	var names []string
	for _, tool := range a.tools {
		names = append(names, tool.Name)
	}
	if got := strings.Join(names, " "); got != "read_file edit write_file bash screenshot view_image bash_output kill_shell grep glob git_checkpoint" {
		t.Fatalf("default tools: %s", got)
	}
	cfg = baseConfig(t)
	cfg.ExcludeBuiltins = []string{toolTask}
	b, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if hasTool(b.tools, toolTask) {
		t.Fatal("todo_write could not be excluded")
	}
}

// The deciding model may be a weaker one; the shapes models were seen to send
// must all read as intended, and the live run that failed on "notes": ["..."]
// must not happen again.
func TestCheckpointArgumentsAcceptTheShapesModelsSend(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{`{"keep":[{"id":"m12","lines":"40-85"}],"notes":[{"id":"m14","note":"tests pass"}]}`, `[{m12 40-85 }] [{m14 tests pass}]`},
		{`{"keep":["m12","#m13: 40-85, 90"],"notes":["m14: tests pass","m15 - build ok"]}`, `[{m12  } {m13 40-85, 90 }] [{m14 tests pass} {m15 build ok}]`},
		{`{"keep":{"id":"m12"},"notes":{"m15":"b","m14":"a"}}`, `[{m12  }] [{m14 a} {m15 b}]`},
		{`{}`, `[] []`},
	} {
		var a checkpointArgs
		if err := json.Unmarshal([]byte(tc.raw), &a); err != nil {
			t.Fatalf("%s: %v", tc.raw, err)
		}
		if got := fmt.Sprint(a.Keep, a.Notes); got != tc.want {
			t.Fatalf("%s:\n got %s\nwant %s", tc.raw, got, tc.want)
		}
	}
	var a checkpointArgs
	if err := json.Unmarshal([]byte(`{"keep":["no id here"]}`), &a); err == nil {
		t.Fatal("a keep entry without a block id was accepted")
	}
}
