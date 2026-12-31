package axon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAgentWithoutNudgesGetsNone(t *testing.T) {
	dir := t.TempDir()
	manifestPath := filepath.Join(dir, "axon.yaml")
	if err := os.WriteFile(manifestPath, []byte(`
kind: agent
name: silent-agent
instructions: You are quiet.
model:
  use: testplug
  model: m1
tools:
  read:
  write:
  shell:
`), 0o644); err != nil {
		t.Fatal(err)
	}

	m, err := LoadManifest(manifestPath)
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}

	// Model writes a file, runs `cat`, emits a dangling colon, then finishes —
	// with zero nudges configured, ZERO nudge text may ever be injected.
	tcWrite := ToolCall{ID: "c1", Type: "function"}
	tcWrite.Function.Name = "write_file"
	tcWrite.Function.Arguments = `{"path":"a.txt","content":"hello\n"}`
	tcCat := ToolCall{ID: "c2", Type: "function"}
	tcCat.Function.Name = "bash"
	tcCat.Function.Arguments = `{"command":"cat a.txt"}`

	model := &recordingModel{
		replies: []*Msg{
			{Role: "assistant", ToolCalls: []ToolCall{tcWrite}},
			{Role: "assistant", ToolCalls: []ToolCall{tcCat}},
			{Role: "assistant", Content: "Done:"},
		},
	}

	ag, err := NewFromManifest(m, ManifestOptions{Model: model, Cwd: t.TempDir()})
	if err != nil {
		t.Fatalf("NewFromManifest: %v", err)
	}
	defer ag.Close()

	res, err := ag.Step(context.Background(), "create a.txt and read it")
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if res.Assistant != "Done:" {
		t.Fatalf("expected agent without nudges to finish on first reply without being sent back; got %q after %d model calls", res.Assistant, len(model.reqs))
	}
	if len(model.reqs) != 3 {
		t.Fatalf("expected 3 model calls (no turn-end nudge), got %d", len(model.reqs))
	}
	for _, req := range model.reqs {
		for _, msg := range req.Messages {
			if strings.Contains(msg.Content, "[runtime note:") || strings.Contains(msg.Content, "[tip:") {
				t.Fatalf("agent without nudges received nudge text: %q", msg.Content)
			}
		}
	}
}

func TestManifestCustomNudgesFireAtExactMomentsWithoutTouchingGo(t *testing.T) {
	dir := t.TempDir()
	manifestPath := filepath.Join(dir, "axon.yaml")
	if err := os.WriteFile(manifestPath, []byte(`
kind: agent
name: nudged-agent
instructions: You follow nudges.
model:
  use: testplug
  model: m1
tools:
  write:
  shell:
  goal:
nudges:
  - when: shell used for reading
    say: "[custom: please use read_file instead of cat]"
  - when: about to finish unchecked
    say: "[custom: run a test before finishing]"
`), 0o644); err != nil {
		t.Fatal(err)
	}

	m, err := LoadManifest(manifestPath)
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}

	tcWrite := ToolCall{ID: "c1", Type: "function"}
	tcWrite.Function.Name = "write_file"
	tcWrite.Function.Arguments = `{"path":"a.txt","content":"hello\n"}`
	tcCat := ToolCall{ID: "c2", Type: "function"}
	tcCat.Function.Name = "bash"
	tcCat.Function.Arguments = `{"command":"cat a.txt"}`

	model := &recordingModel{
		replies: []*Msg{
			{Role: "assistant", ToolCalls: []ToolCall{tcWrite}},
			{Role: "assistant", ToolCalls: []ToolCall{tcCat}},
			{Role: "assistant", Content: "All done."},
			{Role: "assistant", Content: "Verified and done."},
		},
	}

	ag, err := NewFromManifest(m, ManifestOptions{Model: model, Cwd: t.TempDir()})
	if err != nil {
		t.Fatalf("NewFromManifest: %v", err)
	}
	defer ag.Close()

	res, err := ag.Step(context.Background(), "make a.txt")
	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if res.Assistant != "Verified and done." {
		t.Fatalf("assistant = %q, want Verified and done.", res.Assistant)
	}

	// Verify the shell-used-for-reading custom nudge landed on the bash tool result.
	var sawShellNudge bool
	for _, msg := range model.reqs[2].Messages {
		if msg.Role == "tool" && msg.ToolCallID == "c2" && strings.Contains(msg.Content, "[custom: please use read_file instead of cat]") {
			sawShellNudge = true
		}
	}
	if !sawShellNudge {
		t.Fatalf("custom shell-used-for-reading nudge did not arrive: %+v", model.reqs[2].Messages)
	}

	// Verify the about-to-finish-unchecked custom nudge sent the turn back once.
	if len(model.reqs) != 4 {
		t.Fatalf("expected 4 model calls (sent back once), got %d", len(model.reqs))
	}
	lastReq := model.reqs[3].Messages
	lastMsg := lastReq[len(lastReq)-1]
	if !strings.Contains(lastMsg.Content, "[custom: run a test before finishing]") {
		t.Fatalf("custom about-to-finish-unchecked nudge did not arrive: %+v", lastMsg)
	}
}

func TestManifestRejectsUnknownNudgeMomentWithLineNumber(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "axon.yaml")
	if err := os.WriteFile(path, []byte("kind: agent\nname: bad\ninstructions: hi\nmodel:\n  use: fake\n  model: m1\nnudges:\n  - when: mars aligns with jupiter\n    say: look up\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := LoadManifest(path)
	if err == nil {
		t.Fatal("expected error for unknown moment")
	}
	if !strings.Contains(err.Error(), "line 8") || !strings.Contains(err.Error(), "mars aligns with jupiter") {
		t.Fatalf("error = %q, want line 8 and moment name", err.Error())
	}
}

func TestManifestEditFailedTwiceFiresOnSoloAgent(t *testing.T) {
	// Even without brother/council, a solo agent that declares "edit failed twice"
	// receives its custom nudge after 2 consecutive syntax/build check failures.
	m, err := ParseManifest([]byte(`
kind: agent
name: careful-coder
instructions: Be careful.
model:
  use: testplug
  model: m1
tools:
  write:
nudges:
  - when: edit failed twice
    say: Stop guessing. Read the file again.
`), "axon.yaml", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	ag, err := NewFromManifest(m, ManifestOptions{Model: scriptedModel{}, Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer ag.Close()

	// Seed session with a user message and one prior failing write_file.
	ag.session.Append(Msg{Role: "user", Content: "fix main.go"})
	tc1 := ToolCall{ID: "w1", Type: "function"}
	tc1.Function.Name = toolWrite
	tc1.Function.Arguments = `{"path":"main.go","content":"bad"}`
	ag.session.Append(Msg{Role: "assistant", ToolCalls: []ToolCall{tc1}})
	ag.session.Append(Msg{Role: "tool", ToolCallID: "w1", ToolName: toolWrite, Content: "saved main.go\ncheck: FAILED syntax error"})

	got := ag.crew().resultNudge(toolWrite, json.RawMessage(`{"path":"main.go","content":"bad2"}`), "saved main.go\ncheck: FAILED syntax error")
	if !strings.Contains(got, "Stop guessing. Read the file again.") {
		t.Fatalf("solo edit-failed-twice nudge = %q", got)
	}
}

// A max is a promise per request, whatever kind of moment the nudge waits for.
func TestNudgeMaxHoldsForToolResultMoments(t *testing.T) {
	cfg := baseConfig(t)
	cfg.Nudges = []Nudge{{When: MomentShellUsedForReading, Say: "USE_READ_FILE", Max: 1}}
	reads := 0
	cfg.Model = funcModel{fn: func(context.Context, Request) (*Msg, error) {
		if reads++; reads%4 == 0 {
			return &Msg{Role: "assistant", Content: "done"}, nil
		}
		return toolCallMsg(fmt.Sprintf("c%d", reads), toolExec, `{"command":"cat notes.txt"}`), nil
	}}
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	for request := 1; request <= 2; request++ {
		if _, err := a.Step(context.Background(), "read the notes"); err != nil {
			t.Fatal(err)
		}
		said := 0
		for _, m := range a.session.Messages {
			said += strings.Count(m.Content, "USE_READ_FILE")
		}
		if said != request {
			t.Fatalf("after %d requests the nudge was said %d times, want once per request", request, said)
		}
	}
}

// Coder used to say nothing extra to an agent working without reviewers.
func TestShellReadingTipKnowsWhetherReviewersArePresent(t *testing.T) {
	cfg := baseConfig(t)
	cfg.Nudges = []Nudge{{When: MomentShellUsedForReadingWithReview, Say: "TIP"}}
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if got := a.crew().resultNudge(toolExec, json.RawMessage(`{"command":"cat main.go"}`), "exit_code: 0\nhi"); got != "" {
		t.Fatalf("a solo agent heard the reviewers' tip: %q", got)
	}
}

func TestReplayEveryMomentFiresExpectedWords(t *testing.T) {
	// Replay every failing situation against a single agent configured with
	// explicit nudges (matching Coder's manifest), verifying exact moments & words.
	nudges := []Nudge{
		{When: MomentEditFailedTwiceWithBrother, Say: "N_EDITS_BRO"},
		{When: MomentCleanScreenshotWithReview, Say: "N_CLEAN_SHOT"},
		{When: MomentScreenshotsBrokenTwice, Say: "N_SHOTS_BROKEN"},
		{When: MomentScreenshotBrokenWithReview, Say: "N_SHOT_BROKEN"},
		{When: MomentEditsFailedCheckTwice, Say: "N_DELEGATE_NOW"},
		{When: MomentCommandsFailedThree, Say: "N_CMDS_FAIL"},
		{When: MomentShellProbingWithCouncil, Say: "N_PROBE_COUNCIL:{count}"},
		{When: MomentShellProbingWithBrother, Say: "N_PROBE_BRO:{count}"},
		{When: MomentShellUsedForReadingWithReview, Say: "N_READ_TIP"},
		{When: MomentCouncilReviewedTwice, Say: "N_BATCH_FIX:{count}"},
		{When: MomentBrotherSaidStop, Say: "N_BRO_STOP"},
		{When: MomentReviewRejected, Say: "N_QUALITY"},
		{When: MomentFilesReadBeforeWrite, Say: "N_ROUTE"},
		{When: MomentVisualFilesReadBeforeWrite, Say: "N_VROUTE"},
	}
	brother := fnTool("brother", func(context.Context, json.RawMessage) (string, error) { return "ok", nil })
	council := fnTool("council", func(context.Context, json.RawMessage) (string, error) { return "ok", nil })

	mkAgent := func(extra ...Tool) *Agent {
		cfg := baseConfig(t)
		cfg.Tools = extra
		cfg.Nudges = nudges
		a, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { a.Close() })
		a.session.Append(Msg{Role: "user", Content: "do work"})
		return a
	}

	// 1. Clean screenshot with review
	a := mkAgent(brother, council)
	if got := a.crew().resultNudge("screenshot", nil, `{"problems":[]}`); got != "\nN_CLEAN_SHOT" {
		t.Errorf("clean screenshot = %q", got)
	}
	// 2. First broken screenshot with review
	if got := a.crew().resultNudge("screenshot", nil, `{"problems":["err"]}`); got != "\nN_SHOT_BROKEN" {
		t.Errorf("broken screenshot = %q", got)
	}
	// 3. Second consecutive broken screenshot with council
	a.session.Append(Msg{Role: "tool", ToolName: "screenshot", Content: `{"problems":["err1"]}`})
	if got := a.crew().resultNudge("screenshot", nil, `{"problems":["err2"]}`); got != "\nN_SHOTS_BROKEN" {
		t.Errorf("2nd broken screenshot = %q", got)
	}
	// 4. Shell used for reading
	a = mkAgent(brother, council)
	if got := a.crew().resultNudge(toolExec, json.RawMessage(`{"command":"cat main.go"}`), "exit_code: 0\nhi"); got != "\nN_READ_TIP" {
		t.Errorf("shell read tip = %q", got)
	}
	// 5. 3 consecutive failing commands with council
	a = mkAgent(brother, council)
	a.session.Append(Msg{Role: "tool", ToolName: toolExec, Content: "exit_code: 1\nfail1"})
	a.session.Append(Msg{Role: "tool", ToolName: toolExec, Content: "exit_code: 1\nfail2"})
	if got := a.crew().resultNudge(toolExec, json.RawMessage(`{"command":"go test"}`), "exit_code: 1\nfail3"); got != "\nN_CMDS_FAIL" {
		t.Errorf("3 bash fails = %q", got)
	}
	// 6. Shell probing with council vs brother only
	a = mkAgent(brother, council)
	a.session.Append(Msg{Role: "tool", ToolName: toolExec, Content: "exit_code: 0\n1"})
	a.session.Append(Msg{Role: "tool", ToolName: toolExec, Content: "exit_code: 0\n2"})
	if got := a.crew().resultNudge(toolExec, json.RawMessage(`{"command":"ls"}`), "exit_code: 0\n3"); got != "\nN_PROBE_COUNCIL:3" {
		t.Errorf("probing with council = %q", got)
	}
	a = mkAgent(brother)
	a.session.Append(Msg{Role: "tool", ToolName: toolExec, Content: "exit_code: 0\n1"})
	a.session.Append(Msg{Role: "tool", ToolName: toolExec, Content: "exit_code: 0\n2"})
	if got := a.crew().resultNudge(toolExec, json.RawMessage(`{"command":"ls"}`), "exit_code: 0\n3"); got != "\nN_PROBE_BRO:3" {
		t.Errorf("probing with brother = %q", got)
	}
	// 7. Edit failed twice with brother
	a = mkAgent(brother, council)
	tcW := toolCallMsg("w1", toolWrite, `{"path":"app.go"}`)
	a.session.Append(*tcW)
	a.session.Append(Msg{Role: "tool", ToolCallID: "w1", ToolName: toolWrite, Content: "saved\ncheck: FAILED"})
	if got := a.crew().resultNudge(toolWrite, json.RawMessage(`{"path":"app.go"}`), "saved\ncheck: FAILED"); got != "\nN_EDITS_BRO" {
		t.Errorf("edit failed twice with brother = %q", got)
	}
	// 8. Edits failed check twice (delegateDue)
	a = mkAgent(brother, council)
	a.session.Append(*toolCallMsg("w1", toolWrite, `{"path":"app.go"}`))
	a.session.Append(Msg{Role: "tool", ToolCallID: "w1", ToolName: toolWrite, Content: "saved"})
	a.session.Append(*toolCallMsg("e1", toolExec, `{"command":"go test"}`))
	a.session.Append(Msg{Role: "tool", ToolCallID: "e1", ToolName: toolExec, Content: "exit_code: 1\nFAIL"})
	a.session.Append(*toolCallMsg("w2", toolWrite, `{"path":"app.go"}`))
	a.session.Append(Msg{Role: "tool", ToolCallID: "w2", ToolName: toolWrite, Content: "saved"})
	if got := a.crew().resultNudge(toolExec, json.RawMessage(`{"command":"go test"}`), "exit_code: 1\nFAIL"); got != "\nN_DELEGATE_NOW" {
		t.Errorf("delegateDue = %q", got)
	}
	// 9. Council reviewed twice + review rejected
	a = mkAgent(brother, council)
	a.session.Append(*toolCallMsg("cc1", "council", `{"prompt":"check"}`))
	a.session.Append(Msg{Role: "tool", ToolCallID: "cc1", ToolName: "council", Content: "PASS"})
	if got := a.crew().resultNudge("council", nil, "FAIL"); got != "\nN_BATCH_FIX:2\nN_QUALITY" {
		t.Errorf("council review #2 FAIL = %q", got)
	}
	// 10. Brother said stop
	a = mkAgent(brother, council)
	if got := a.crew().resultNudge("brother", nil, "YES. STOP and ship."); got != "\nN_BRO_STOP" {
		t.Errorf("brother stop = %q", got)
	}
	// 11. Files read before write (route note vs visual route note)
	a = mkAgent(brother, council)
	a.session.Append(Msg{Role: "tool", ToolName: toolRead, Content: "code"})
	if got := a.crew().noteBeforeCall(); got != "N_ROUTE" {
		t.Errorf("route note = %q", got)
	}
	a = mkAgent(brother, council)
	a.settings.Review.Contract = "CONTRACT.md"
	a.session.Append(Msg{Role: "tool", ToolName: toolRead, Content: "code"})
	if got := a.crew().noteBeforeCall(); got != "N_VROUTE" {
		t.Errorf("visual route note = %q", got)
	}
}

func TestRuntimeNoHardcodedNudgeText(t *testing.T) {
	if _, err := os.Stat(filepath.Join("playbook", "nudges.go")); !os.IsNotExist(err) {
		t.Fatal("runtime/playbook/nudges.go still exists; nudge text must live in agent manifests")
	}
	forbidden := []string{
		"Stop piecemeal guessing",
		"2+ consecutive screenshots reported",
		"3 consecutive test/command failures",
		"shell probes without advancing deliverables",
		"use read_file(path, offset, limit) or grep/glob instead of bash",
		"batch ALL remaining high-impact fixes into ONE final edit round",
		"your own edits have failed the check twice",
		"files changed since the last check ran.",
		"the last check after your change failed",
		"your last reply copied a runtime summary",
		"your last reply wrote a tool call as text",
		"your last reply ended with ':'",
		"ONLY use delegate_file if this asks for single-file dense algorithmic",
		"visual contract task — after brother locks CONTRACT.md",
	}
	for _, dir := range []string{".", "playbook"} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			data, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			src := string(data)
			for _, phrase := range forbidden {
				if strings.Contains(src, phrase) {
					t.Errorf("%s/%s still contains hardcoded nudge text %q", dir, name, phrase)
				}
			}
		}
	}
}
