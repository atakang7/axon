package session

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/internal/model"
	"github.com/atakang7/axon/v2/internal/tools"
)

type runBuilder struct {
	s *Session
	n int
}

func (b *runBuilder) call(name string, args map[string]any, result string, failed bool) {
	b.n++
	id := fmt.Sprintf("c%d", b.n)
	raw, _ := json.Marshal(args)
	tc := model.ToolCall{ID: id, Type: "function"}
	tc.Function.Name, tc.Function.Arguments = name, string(raw)
	b.s.Append(model.Msg{Role: "assistant", ToolCalls: []model.ToolCall{tc}})
	b.s.Append(model.Msg{Role: "tool", ToolCallID: id, ToolName: name, Content: result, ToolFailed: failed})
}

func (b *runBuilder) user(text string)      { b.s.Append(model.Msg{Role: "user", Content: text}) }
func (b *runBuilder) assistant(text string) { b.s.Append(model.Msg{Role: "assistant", Content: text}) }

func newRunBuilder(t *testing.T) *runBuilder {
	s := newTestSession(t)
	s.Append(model.Msg{Role: "system", Content: "system prompt"})
	return &runBuilder{s: s}
}

// openRunTail adds a current run long enough that the tail rule does not
// protect the closed runs under test.
func (b *runBuilder) openRunTail() {
	b.user("next request")
	for i := 0; i < 4; i++ {
		b.call(tools.Search, map[string]any{"pattern": fmt.Sprintf("p%d", i)}, "no match", false)
	}
}

func viewByID(view []model.Msg) map[string]model.Msg {
	out := map[string]model.Msg{}
	for _, m := range view {
		if m.ID != "" {
			out[m.ID] = m
		}
	}
	return out
}

func TestStaleCacheEntriesBecomeStubsWithoutTouchingTheLog(t *testing.T) {
	b := newRunBuilder(t)
	b.user("fix a.go")
	b.call(tools.Read, map[string]any{"path": "a.go"}, "package a // v1 "+strings.Repeat("x", 3000), false)
	firstRead := b.s.Messages[len(b.s.Messages)-1].ID
	b.call(tools.Exec, map[string]any{"command": "go test ./..."}, "FAIL old", false)
	oldTest := b.s.Messages[len(b.s.Messages)-1].ID
	b.call(tools.Write, map[string]any{"path": "a.go", "mode": "save", "content": strings.Repeat("new body ", 200)}, "wrote a.go", false)
	b.call(tools.Exec, map[string]any{"command": "go test ./..."}, "ok", false)
	b.assistant("fixed a.go")
	b.openRunTail()
	original := b.s.Messages[2].Content

	full := b.s.ContextView(-1)
	view := viewByID(full)
	if got := view[firstRead].Content; !strings.Contains(got, "read a.go") || !strings.Contains(got, "edited after this") || strings.Contains(got, "package a") {
		t.Fatalf("a read of a file edited later is not one line: %s", got)
	}
	if got := view[oldTest].Content; !strings.Contains(got, "an older copy") || strings.Contains(got, "FAIL old") {
		t.Fatalf("repeated command output is not one line: %s", got)
	}

	for _, m := range b.s.ContextView(-1) {
		for _, tc := range m.ToolCalls {
			if tc.Function.Name == tools.Write && strings.Contains(tc.Function.Arguments, "new body") {
				t.Fatal("write body of a closed run is still in context")
			}
		}
	}
	if b.s.Messages[2].Content != original {
		t.Fatal("the log itself was rewritten")
	}
	// Windowed (non-semantic) agents see the log unchanged.
	for _, m := range b.s.ContextMessages(0) {
		if strings.Contains(m.Content, "superseded") || strings.Contains(m.Content, "edited later") {
			t.Fatal("stubs leaked into a non-semantic view")
		}
	}
}

func TestOpenRunKeepsReadsOfFilesItIsEditing(t *testing.T) {
	b := newRunBuilder(t)
	b.user("edit b.go")
	b.call(tools.Read, map[string]any{"path": "b.go"}, strings.Repeat("b", 2000), false)
	read := b.s.Messages[len(b.s.Messages)-1].ID
	b.call(tools.Write, map[string]any{"path": "b.go", "mode": "replace_string", "old_str": "b", "content": "c"}, "ok", false)
	for i := 0; i < 4; i++ {
		b.call(tools.Search, map[string]any{"pattern": fmt.Sprint(i)}, "none", false)
	}
	if got := viewByID(b.s.ContextView(-1))[read].Content; strings.Contains(got, "edited later") {
		t.Fatal("the current run lost the read it is editing from")
	}
}

func TestFoldedRunKeepsTheRequestVerbatimAndPairsStayValid(t *testing.T) {
	b := newRunBuilder(t)
	request := "please make the build green and keep the API unchanged"
	b.user(request)
	b.call(tools.Read, map[string]any{"path": "pkg/a.go"}, strings.Repeat("a", 4000), false)
	b.call(tools.Write, map[string]any{"path": "pkg/a.go", "mode": "save", "content": strings.Repeat("z", 4000)}, "ok", false)
	b.call(tools.Exec, map[string]any{"command": "go build ./..."}, "boom", true)
	failure := b.s.Messages[len(b.s.Messages)-1].ID
	b.assistant("build still fails in pkg/a.go")
	b.openRunTail()
	runs := ClosedRuns(b.s)
	if len(runs) != 1 || !b.s.FoldRun(runs[0]) {
		t.Fatal("could not fold the finished run")
	}
	if b.s.FoldRun(runs[0]) {
		t.Fatal("folding is not idempotent")
	}

	view := b.s.ContextMessages(-1)
	var card, answer string
	calls := map[string]bool{}
	for i, m := range view {
		// The request is the user's words alone; its answer follows; one
		// history note after them says what the work did.
		if m.Role == "user" && m.Content == request && i+2 < len(view) {
			answer = view[i+1].Content
			card = view[i+2].Content
		}
		// Cards are never the assistant's own words: a model copies those.
		if m.Role == "assistant" && LooksLikeCardEcho(m.Content) {
			t.Fatalf("a card is rendered as an assistant turn: %.80s", m.Content)
		}
		for _, tc := range m.ToolCalls {
			calls[tc.ID] = true
		}
		if m.Role == "tool" && !calls[m.ToolCallID] {
			t.Fatalf("tool result %s has no call before it", m.ToolCallID)
		}
		if strings.Contains(m.Content, strings.Repeat("a", 4000)) {
			t.Fatal("folded run content is still in context")
		}
	}
	for _, want := range []string{"[runtime note: work done on the requests above", "read 1 file(s)", "wrote pkg/a.go", "still failing: go build ./... (#" + failure + ")"} {
		if !strings.Contains(card, want) {
			t.Fatalf("card lacks %q:\n%s", want, card)
		}
	}
	if answer != "build still fails in pkg/a.go" {
		t.Fatalf("the run's answer is not its own assistant turn: %q", answer)
	}
}
