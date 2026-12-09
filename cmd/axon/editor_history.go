package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/atakang7/axon/v2"
)

// stepInput is a step's prompt with its attachments: each image must be a
// readable file; files are listed after the prompt by absolute path, for the
// model to read with its tools.
func stepInput(r editorRequest) (string, []string, error) {
	var images []string
	for _, p := range r.Images {
		abs, err := filepath.Abs(p)
		if err != nil {
			return "", nil, err
		}
		if fi, err := os.Stat(abs); err != nil || fi.IsDir() {
			return "", nil, fmt.Errorf("Attached image %s cannot be read", p)
		}
		images = append(images, abs)
	}
	text := strings.TrimSpace(r.Text)
	if len(r.Files) > 0 {
		var b strings.Builder
		if text != "" {
			b.WriteString(text + "\n\n")
		}
		b.WriteString("Attached files:")
		for _, p := range r.Files {
			abs, err := filepath.Abs(p)
			if err != nil {
				return "", nil, err
			}
			if _, err := os.Stat(abs); err != nil {
				return "", nil, fmt.Errorf("Attached file %s cannot be read", p)
			}
			b.WriteString("\n- " + abs)
		}
		text = b.String()
	}
	if text == "" && len(images) > 0 {
		text = "Inspect the attached image."
	}
	return text, images, nil
}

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
