package session

import (
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/internal/model"
	"github.com/atakang7/axon/v2/internal/tools"
)

func TestRenderTrim(t *testing.T) {
	m := model.Msg{ID: "m3", Content: "[#m3]\nl1\nl2\nl3\nl4"}
	if renderTrim(m, nil) != m.Content || renderTrim(m, &Trim{Kept: true}) != m.Content {
		t.Error("nil or kept trims keep the block")
	}
	if got := renderTrim(m, &Trim{Note: "gone"}); got != "[#m3 note: gone]" {
		t.Errorf("note = %q", got)
	}
	got := renderTrim(m, &Trim{Spans: [][2]int{{0, 1}, {3, 2}, {4, 9}, {1, 1}, {3, 4}}})
	if want := "[#m3 trimmed: 3 of 4 lines kept; read the file again for the rest]\nl1\n…\nl3\nl4"; got != want {
		t.Errorf("spans = %q", got)
	}
	s := newTestSession(t)
	s.Append(model.Msg{Role: "system", Content: "sys"})
	s.Append(model.Msg{Role: "user", Content: "go"})
	tc := model.ToolCall{ID: "c1", Type: "function"}
	tc.Function.Name, tc.Function.Arguments = tools.Read, `{"path":"x"}`
	s.Append(model.Msg{Role: "assistant", ToolCalls: []model.ToolCall{tc}})
	s.Append(model.Msg{Role: "tool", ToolCallID: "c1", ToolName: tools.Read, Content: "one\ntwo"})
	id := s.Messages[len(s.Messages)-1].ID
	s.Trims = map[string]*Trim{id: {Spans: [][2]int{{2, 2}}}}
	if view := strings.Join(contents(s.ContextMessages(-1)), "\n"); !strings.Contains(view, "trimmed: 1 of 2") {
		t.Errorf("trim not rendered:\n%s", view)
	}
}

func contents(ms []model.Msg) []string {
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = m.Content
	}
	return out
}
