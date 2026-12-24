package voice

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/persona"
	"github.com/atakang7/axon/v2/internal/stream"
)

// What the user asks to forget is gone, also when Axon only picked it up while
// they talked, and what was said before does not bring it back.
func TestWhatTheUserAsksToForgetStaysForgotten(t *testing.T) {
	known := stream.New()
	m := LoadCompanionMemory(known, t.TempDir())
	d := persona.LoadDossier(known, t.TempDir())
	now := time.Now()
	for i := range 14 {
		m.Record(now.Add(time.Duration(i)*time.Second), "User", fmt.Sprintf("turn %d", i))
	}
	m.ApplyFold("", []string{"Is seeing Ada", "Likes jazz"})

	forget := func(line string) error {
		args, _ := json.Marshal(map[string]any{"category": "people", "key": line, "remove": true})
		_, err := d.Learn(args)
		return err
	}
	if err := forget("ada"); err == nil || !strings.Contains(err.Error(), "whole line") {
		t.Errorf("a line that isn't there: %v", err)
	}
	if err := forget("- Is seeing Ada"); err != nil {
		t.Fatal(err)
	}
	if s := m.FormatContext(now); strings.Contains(s, "Ada") || !strings.Contains(s, "jazz") {
		t.Errorf("after forgetting Ada:\n%s", s)
	}
	prompt, ok := m.FoldPrompt()
	if !ok || !strings.Contains(prompt, "asked to forget this") || !strings.Contains(prompt, "- Is seeing Ada") {
		t.Errorf("the summary isn't told: %v\n%s", ok, prompt)
	}
	m.ApplyFold("They talked.", []string{"is seeing Ada"})
	if s := m.FormatContext(now); strings.Contains(s, "Ada") {
		t.Errorf("it came back:\n%s", s)
	}
}
