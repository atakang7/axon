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
	m.ApplyFold("They spoke of Ada.", nil) // it was being written meanwhile
	if err := d.Upsert("people", "ex", "Ada, his ex"); err != nil {
		t.Fatal(err)
	}
	if err := forget("ex"); err != nil {
		t.Fatal(err)
	}
	if s := m.FormatContext(now); !strings.Contains(s, "Never bring it up:\n- Ada, his ex") {
		t.Errorf("nothing warns of the summary:\n%s", s)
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

// "Do you remember" does not dig up what the user asked to forget, until they
// tell it again. What is only done is no secret.
func TestRememberingLeavesOutWhatWasForgotten(t *testing.T) {
	known := stream.New()
	e := persona.Open(known, t.TempDir(), "", nil)
	b := &Brain{Persona: e}
	e.RecordFold("They had coffee with Ada.", []string{"Likes Ada", "Drinks coffee"})
	e.RecordFold("", []string{"likes ada"})
	for _, f := range [][3]string{{"people", "crush", "Likes Ada"}, {"active_arcs", "exam", "Exam on Friday"}} {
		if err := e.Dossier.Upsert(f[0], f[1], f[2]); err != nil {
			t.Fatal(err)
		}
		if err := e.Dossier.Remove(f[0], f[1]); err != nil {
			t.Fatal(err)
		}
	}
	recall := func() (out struct {
		Episodes  []persona.JournalEntry
		Forgotten []string
	}) {
		raw, _ := b.execTool(t.Context(), "recall_memory", `{"query":"ada"}`)
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	got := recall()
	if len(got.Episodes) != 1 || fmt.Sprint(got.Episodes[0].Facts) != "[Drinks coffee]" || fmt.Sprint(got.Forgotten) != "[Likes Ada]" {
		t.Errorf("remembers %+v", got)
	}
	// A slow clock gives a summary and what is forgotten right after it one time.
	if s := known.All("talk/forgotten/"); len(s) != 1 || len(persona.Forgotten(known, s[0].At)) != 1 {
		t.Errorf("forgotten at the same moment is missed: %+v", s)
	}
	if err := e.Dossier.Upsert("people", "crush", "likes Ada"); err != nil {
		t.Fatal(err)
	}
	if got = recall(); len(got.Episodes) != 2 || len(got.Forgotten) != 0 {
		t.Errorf("told again, it remembers %+v", got)
	}
}
