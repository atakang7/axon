package voice

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/atakang7/axon/v2/internal/tool"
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

func (m *toolLover) StreamComplete(_ context.Context, _ []ChatMessage, tools []tool.Def, say func(string)) (ChatMessage, error) {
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

type dropsAfterTools struct{ toolLover }

func (m *dropsAfterTools) StreamComplete(ctx context.Context, msgs []ChatMessage, tools []tool.Def, say func(string)) (ChatMessage, error) {
	if m.calls > 0 {
		return ChatMessage{}, errors.New("connection reset")
	}
	return m.toolLover.StreamComplete(ctx, msgs, tools, say)
}

// Work that was done is not reported as a failure, which would have it done
// twice, and the next turn knows about it.
func TestALostConnectionAfterTheWork(t *testing.T) {
	mem := LoadCompanionMemory(t.TempDir())
	b := &Brain{Model: &dropsAfterTools{}, Memory: mem}
	heard := ""
	res, err := b.HandleStream(context.Background(), "do it", func(d string) { heard += d }, nil)
	if err != nil || res.Spoken != lostPartway || heard != lostPartway {
		t.Fatalf("said %q, heard %q, %v", res.Spoken, heard, err)
	}
	if !strings.Contains(mem.FormatContext(time.Now()), "ACTION EXECUTED") {
		t.Error("forgot what it did")
	}
}

// What is said while the memory is being summed up is not lost.
func TestTurnsDuringAFoldAreKept(t *testing.T) {
	m := LoadCompanionMemory("")
	at := time.Now()
	add := func(n int) {
		for range n {
			at = at.Add(time.Second)
			m.Record(at, "User", "turn "+at.String())
		}
	}
	add(hotWindowCap + foldBatchMin)
	if _, ok := m.FoldPrompt(); !ok {
		t.Fatal("nothing to fold")
	}
	add(2)
	m.ApplyFold(strings.Repeat("ş", 400), nil)
	if len(m.PendingFold) != 2 || !utf8.ValidString(m.Digest) {
		t.Errorf("%d turns wait, digest valid: %v", len(m.PendingFold), utf8.ValidString(m.Digest))
	}
}
