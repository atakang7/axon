package main

import (
	"strings"
	"unicode/utf8"

	"github.com/atakang7/axon/v2"
)

func todosOf(s *axon.Session) []axon.Todo {
	if s == nil {
		return []axon.Todo{}
	}
	return append([]axon.Todo{}, s.Todos...)
}

// historyResultLimit bounds one tool result in a history reply; the session
// file keeps all of it.
const historyResultLimit = 16 << 10

// historyOf is the session's conversation without the system prompt (revert
// notes stay), each tool result cut to historyResultLimit.
func historyOf(s *axon.Session) map[string]any {
	if s == nil {
		return map[string]any{"path": "", "cwd": "", "title": "", "messages": []axon.Msg{}, "todos": []axon.Todo{}}
	}
	msgs := []axon.Msg{}
	for _, m := range s.Messages {
		if m.Role == "system" && !strings.HasPrefix(m.Content, "[the edit to ") {
			continue
		}
		if m.Role == "tool" && len(m.Content) > historyResultLimit {
			cut := historyResultLimit
			for cut > 0 && !utf8.RuneStart(m.Content[cut]) {
				cut--
			}
			m.Content = m.Content[:cut] + "\n[...]"
		}
		msgs = append(msgs, m)
	}
	return map[string]any{"path": s.Path(), "cwd": s.Cwd, "title": s.Title, "messages": msgs, "todos": todosOf(s)}
}
