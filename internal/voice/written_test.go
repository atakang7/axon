package voice

import (
	"context"
	"fmt"
	"testing"
)

func TestWrittenLeavesOutTheCues(t *testing.T) {
	for in, want := range map[string]string{
		"[softly] Yeah... [breath] it's done.": "Yeah... it's done.",
		"Done. [short pause] Want more?":       "Done. Want more?",
		"See [the page](http://x) and a[id]":   "See [the page](http://x) and a[id]",
		"One\n[laughs] two":                    "One\ntwo",
		"[sighs]":                              "",
	} {
		if got := Written(in); got != want {
			t.Errorf("%q became %q, want %q", in, got, want)
		}
	}
}

type toolLover struct{ calls int }

func (m *toolLover) StreamComplete(_ context.Context, _ []ChatMessage, tools []ToolSpec, say func(string)) (ChatMessage, error) {
	if len(tools) == 0 {
		say("Half of it is done.")
		return ChatMessage{Role: "assistant", Content: "Half of it is done."}, nil
	}
	m.calls++
	call := ToolCall{ID: fmt.Sprint(m.calls), Type: "function"}
	call.Function.Name, call.Function.Arguments = "nothing", "{}"
	return ChatMessage{Role: "assistant", ToolCalls: []ToolCall{call}}, nil
}

// However many tools it wants, the user hears an answer.
func TestTheBrainAlwaysAnswers(t *testing.T) {
	b := &Brain{Model: &toolLover{}}
	res, err := b.HandleStream(context.Background(), "do it all", nil, nil)
	if err != nil || res.Spoken != "Half of it is done." {
		t.Fatalf("said %q, %v", res.Spoken, err)
	}
}
