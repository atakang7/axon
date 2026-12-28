package axon

import (
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/internal/session"
)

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
	cfg.ExcludeBuiltins = []string{session.ToolTask}
	b, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	for _, tool := range b.tools {
		if tool.Name == session.ToolTask {
			t.Fatal("todo_write could not be excluded")
		}
	}
}
