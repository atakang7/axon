package axon

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// Consolidation (ORCHESTRATOR.md, rule 3): memory is written off the hot path,
// over a finished slice of transcript, with attention.
//
//   transcript ─┬─ code: names the user used and never corrected ─┐
//               └─ signal? ─ model: extract + reconcile ops ──────┤
//                                                                  ▼
//                     verify by code (quote in the cited message, entities
//                     exist, ids shown) ─▶ add | update | supersede | noop
//
// The model sees the live records that could already say the same thing and
// answers per record: add, update <id> (said again: one record, more
// support), supersede <id> (the user changed their mind), noop. That step is
// what stops the triplicates v1 had. Store gates decide status: the user's
// own words are active at once, an inference waits for a second session.

// TranscriptMsg is one message of a transcript slice.
type TranscriptMsg struct {
	Role string `json:"role"` // user | assistant
	Text string `json:"text"`
}

// Transcript is a slice of one session.
type Transcript struct {
	Session string          `json:"session"` // episode id: "session:<file>"
	Project string          `json:"project"` // project:<id> the session worked in, if any
	Msgs    []TranscriptMsg `json:"msgs"`
}

// LoadTranscript reads an axon session file (JSON) or a Claude Code log
// (JSONL) as a transcript. Tool output and system text are left out.
func LoadTranscript(path string, w *World) (Transcript, error) {
	f, err := os.Open(path)
	if err != nil {
		return Transcript{}, err
	}
	defer f.Close()
	t := Transcript{Session: "session:" + strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))}
	var cwd string
	if strings.HasSuffix(path, ".jsonl") {
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<20), 1<<26)
		for sc.Scan() {
			var d struct {
				Type    string `json:"type"`
				Cwd     string `json:"cwd"`
				Message struct {
					Content json.RawMessage `json:"content"`
				} `json:"message"`
			}
			if json.Unmarshal(sc.Bytes(), &d) != nil || (d.Type != "user" && d.Type != "assistant") {
				continue
			}
			if cwd == "" {
				cwd = d.Cwd
			}
			if text := contentText(d.Message.Content); text != "" && !strings.HasPrefix(text, "<") {
				t.Msgs = append(t.Msgs, TranscriptMsg{Role: d.Type, Text: text})
			}
		}
	} else {
		var s struct {
			Cwd      string `json:"cwd"`
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(bufio.NewReader(f)).Decode(&s); err != nil {
			return t, err
		}
		cwd = s.Cwd
		for _, m := range s.Messages {
			if (m.Role == "user" || m.Role == "assistant") && strings.TrimSpace(m.Content) != "" {
				t.Msgs = append(t.Msgs, TranscriptMsg{Role: m.Role, Text: m.Content})
			}
		}
	}
	if w != nil && cwd != "" {
		t.Project = w.projectFor(cwd)
	}
	return t, nil
}

// contentText is a message's plain text: a string, or the text parts of a
// list (tool calls and results are dropped).
func contentText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	json.Unmarshal(raw, &parts)
	var b []string
	for _, p := range parts {
		if p.Type == "text" && strings.TrimSpace(p.Text) != "" {
			b = append(b, p.Text)
		}
	}
	return strings.TrimSpace(strings.Join(b, "\n"))
}
