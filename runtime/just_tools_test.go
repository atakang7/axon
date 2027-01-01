package axon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestLoopKnowsNoSpecialToolsByName proves that the core turn loop
// (loop.go, tool_call.go, model_call.go) has zero hardcoded knowledge of
// memory, brother, judge/council, goal, or crew.
func TestLoopKnowsNoSpecialToolsByName(t *testing.T) {
	files := []string{"loop.go", "tool_call.go", "model_call.go"}
	forbidden := []string{
		"injectMemory",
		"crew()",
		"reviewerReady",
		"reviewBeforeDone",
		"mayFinish",
		"learnFromRun",
		"resumeWithHelp",
		"askForCheck",
		"askForReview",
		"brother",
		"council",
		"delegate",
		"stateBlock",
		"verification()",
		"DisableNudges",
		"idealNote",
	}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		src := string(data)
		for _, tok := range forbidden {
			if strings.Contains(src, tok) {
				t.Errorf("%s still knows special tool/workflow %q; route through generic Tool.When/OnMoment hooks", f, tok)
			}
		}
	}
}

func TestJustToolsMemoryOnVsOff(t *testing.T) {
	memPath := filepath.Join(t.TempDir(), "memory.jsonl")
	store, err := OpenMemory(testMemory(memPath), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Add(context.Background(), MemoryRecord{
		Kind:   "rule",
		Key:    "prefer-concise",
		Scope:  "global",
		Source: "user",
		Text:   "Always keep answers under 10 words.",
	}); err != nil {
		t.Fatal(err)
	}

	runWith := func(yamlTools string) (reqs []Request, tools []string) {
		t.Helper()
		m, err := ParseManifest([]byte("kind: agent\nname: mem-test\ninstructions: Be helpful.\nmodel:\n  use: testplug\n  model: m1\ntools:\n"+yamlTools), "axon.yaml", nil, "")
		if err != nil {
			t.Fatalf("ParseManifest: %v", err)
		}
		settings := DefaultSettings()
		settings.Memory.Path = memPath
		model := &recordingModel{replies: []*Msg{{Role: "assistant", Content: "Short."}}}
		ag, err := NewFromManifest(m, ManifestOptions{Model: model, Settings: settings, Cwd: t.TempDir()})
		if err != nil {
			t.Fatalf("NewFromManifest: %v", err)
		}
		defer ag.Close()
		if _, err := ag.Step(context.Background(), "keep the answers short"); err != nil {
			t.Fatalf("Step: %v", err)
		}
		for _, ts := range model.reqs[0].Tools {
			tools = append(tools, ts.Name)
		}
		return model.reqs, tools
	}

	reqsOn, toolsOn := runWith("  memory: { when: turn started }\n")
	if !strings.Contains(strings.Join(toolsOn, ","), "memory") {
		t.Fatalf("memory ON did not expose memory tool: %v", toolsOn)
	}
	var sawMemOn bool
	for _, msg := range reqsOn[0].Messages {
		if strings.Contains(msg.Content, "Always keep answers under 10 words.") {
			sawMemOn = true
		}
	}
	if !sawMemOn {
		t.Fatalf("memory ON did not inject stored memory on turn started: %+v", reqsOn[0].Messages)
	}

	reqsOff, toolsOff := runWith("  memory: off\n")
	if len(toolsOff) != 0 {
		t.Fatalf("memory OFF still exposed tools: %v", toolsOff)
	}
	for _, msg := range reqsOff[0].Messages {
		if strings.Contains(msg.Content, "AXON_MEMORY") || strings.Contains(msg.Content, "Always keep answers under 10 words.") {
			t.Fatalf("memory OFF leaked memory into prompt: %q", msg.Content)
		}
	}
}

func TestJustToolsGoalOnVsOff(t *testing.T) {
	runWith := func(yamlTools string) []Request {
		t.Helper()
		m, err := ParseManifest([]byte("kind: agent\nname: goal-test\ninstructions: Edit files.\nmodel:\n  use: testplug\n  model: m1\ntools:\n  write:\n"+yamlTools+"nudges:\n  - when: about to finish unchecked\n    say: \"[check needed]\"\n"), "axon.yaml", nil, "")
		if err != nil {
			t.Fatalf("ParseManifest: %v", err)
		}
		tc := ToolCall{ID: "w1", Type: "function"}
		tc.Function.Name = "write_file"
		tc.Function.Arguments = `{"path":"x.txt","content":"hi"}`
		model := &recordingModel{
			replies: []*Msg{
				{Role: "assistant", ToolCalls: []ToolCall{tc}},
				{Role: "assistant", Content: "Done."},
				{Role: "assistant", Content: "Really done."},
			},
		}
		ag, err := NewFromManifest(m, ManifestOptions{Model: model, Cwd: t.TempDir()})
		if err != nil {
			t.Fatalf("NewFromManifest: %v", err)
		}
		defer ag.Close()
		if _, err := ag.Step(context.Background(), "write x.txt"); err != nil {
			t.Fatalf("Step: %v", err)
		}
		return model.reqs
	}

	reqsOn := runWith("  goal: { when: about to finish }\n")
	if len(reqsOn) != 3 {
		t.Fatalf("goal ON: expected 3 model calls (bounced once on unchecked change), got %d", len(reqsOn))
	}
	var sawChangeBlock bool
	for _, msg := range reqsOn[1].Messages {
		if msg.Role == "system" && strings.Contains(msg.Content, "[change]") {
			sawChangeBlock = true
		}
	}
	if !sawChangeBlock {
		t.Fatalf("goal ON: expected [change] block in prompt")
	}

	reqsOff := runWith("  goal: off\n")
	if len(reqsOff) != 2 {
		t.Fatalf("goal OFF: expected 2 model calls (no bounce), got %d", len(reqsOff))
	}
	for _, req := range reqsOff {
		for _, msg := range req.Messages {
			if strings.Contains(msg.Content, "[change]") || strings.Contains(msg.Content, "[check needed]") {
				t.Fatalf("goal OFF leaked goal state or nudge: %q", msg.Content)
			}
		}
	}
}

func TestJustToolsBrotherOnOffAndMaxCalls(t *testing.T) {
	calls := 0
	broBackend := Tool{
		Name:        "brother",
		Description: "Ask brother",
		Schema:      map[string]any{"type": "object", "properties": map[string]any{"prompt": map[string]any{"type": "string"}}},
		Fn: func(_ context.Context, _ json.RawMessage) (string, error) {
			calls++
			return "AGREED", nil
		},
	}

	// Brother OFF: tool not offered and backend never called.
	mOff, err := ParseManifest([]byte("kind: agent\nname: b-off\ninstructions: hi\nmodel:\n  use: testplug\n  model: m1\ntools:\n  write:\n  brother: off\n"), "axon.yaml", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	modelOff := &recordingModel{replies: []*Msg{{Role: "assistant", Content: "ok"}}}
	agOff, err := NewFromManifest(mOff, ManifestOptions{
		Model:       modelOff,
		Cwd:         t.TempDir(),
		ToolBundles: map[string][]Tool{"brother": {broBackend}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer agOff.Close()
	if _, err := agOff.Step(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	for _, ts := range modelOff.reqs[0].Tools {
		if ts.Name == "brother" || ts.Name == "delegate_file" {
			t.Fatalf("brother OFF still offered %q", ts.Name)
		}
	}
	if calls != 0 {
		t.Fatalf("brother OFF made %d backend calls", calls)
	}

	// Brother ON with max_calls: 1 -> 1st call runs, 2nd call hits budget!
	mOn, err := ParseManifest([]byte("kind: agent\nname: b-on\ninstructions: hi\nmodel:\n  use: testplug\n  model: m1\ntools:\n  write:\n  brother: { max_calls: 1 }\n"), "axon.yaml", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	tcW := toolCallMsg("w1", "write_file", `{"path":"a.go","content":"package a\n"}`)
	tcB1 := toolCallMsg("b1", "brother", `{"prompt":"first"}`)
	tcB2 := toolCallMsg("b2", "brother", `{"prompt":"second"}`)
	modelOn := &recordingModel{
		replies: []*Msg{tcW, tcB1, tcB2, {Role: "assistant", Content: "done"}},
	}
	agOn, err := NewFromManifest(mOn, ManifestOptions{
		Model:       modelOn,
		Cwd:         t.TempDir(),
		ToolBundles: map[string][]Tool{"brother": {broBackend}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer agOn.Close()
	if _, err := agOn.Step(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("brother ON with max_calls=1 ran %d backend calls, want 1", calls)
	}
	var sawBudget bool
	for _, msg := range modelOn.reqs[3].Messages {
		if msg.Role == "tool" && msg.ToolCallID == "b2" && strings.Contains(msg.Content, "budget reached (1") {
			sawBudget = true
		}
	}
	if !sawBudget {
		t.Fatalf("2nd brother call did not hit max_calls=1 budget: %+v", modelOn.reqs[3].Messages)
	}
}

func TestJustToolsJudgeOnOffAndMovedWhen(t *testing.T) {
	judgeCalls := 0
	judgeBackend := Tool{
		Name:        "council",
		Description: "Judge work",
		Schema:      map[string]any{"type": "object", "properties": map[string]any{"prompt": map[string]any{"type": "string"}}},
		Fn: func(_ context.Context, _ json.RawMessage) (string, error) {
			judgeCalls++
			return "PASS", nil
		},
	}

	writeVisual := toolCallMsg("w1", "write_file", `{"path":"index.html","content":"<h1>hi</h1>"}`)

	// 1. Judge OFF -> zero calls, zero review bounce on visual write.
	mOff, err := ParseManifest([]byte("kind: agent\nname: j-off\ninstructions: hi\nmodel:\n  use: testplug\n  model: m1\ntools:\n  write:\n  judge: off\n"), "axon.yaml", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	modelOff := &recordingModel{replies: []*Msg{writeVisual, {Role: "assistant", Content: "shipped"}}}
	agOff, err := NewFromManifest(mOff, ManifestOptions{
		Model:       modelOff,
		Cwd:         t.TempDir(),
		ToolBundles: map[string][]Tool{"judge": {judgeBackend}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer agOff.Close()
	if _, err := agOff.Step(context.Background(), "build page"); err != nil {
		t.Fatal(err)
	}
	if len(modelOff.reqs) != 2 || judgeCalls != 0 {
		t.Fatalf("judge OFF: reqs=%d calls=%d, want 2 and 0", len(modelOff.reqs), judgeCalls)
	}

	// 2. Judge ON at default `when: about to finish` -> bounces at turn end!
	mDefault, err := ParseManifest([]byte("kind: agent\nname: j-finish\ninstructions: hi\nmodel:\n  use: testplug\n  model: m1\ntools:\n  write:\n  judge: { when: about to finish, max_calls: 2, max_rounds: 1 }\n"), "axon.yaml", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	modelFinish := &recordingModel{
		replies: []*Msg{
			writeVisual,
			{Role: "assistant", Content: "first try"},
			{Role: "assistant", Content: "after review note"},
		},
	}
	agFinish, err := NewFromManifest(mDefault, ManifestOptions{
		Model:       modelFinish,
		Cwd:         t.TempDir(),
		ToolBundles: map[string][]Tool{"judge": {judgeBackend}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer agFinish.Close()
	if _, err := agFinish.Step(context.Background(), "build page"); err != nil {
		t.Fatal(err)
	}
	if len(modelFinish.reqs) != 3 {
		t.Fatalf("judge at about-to-finish: expected 3 requests (bounced once at finish), got %d", len(modelFinish.reqs))
	}
	// Request 2 (right after write_file) must NOT have had a judge trigger yet.
	for _, msg := range modelFinish.reqs[1].Messages {
		if msg.Role == "tool" && strings.Contains(msg.Content, "council") {
			t.Fatalf("judge at about-to-finish fired early on write_file: %q", msg.Content)
		}
	}

	// 3. Move Judge to `when: after file write` in axon.yaml -> fires immediately
	//    on write_file AND does NOT bounce at `about to finish`!
	mMoved, err := ParseManifest([]byte("kind: agent\nname: j-moved\ninstructions: hi\nmodel:\n  use: testplug\n  model: m1\ntools:\n  write:\n  judge: { when: after file write, max_calls: 2 }\n"), "axon.yaml", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	modelMoved := &recordingModel{
		replies: []*Msg{
			writeVisual,
			{Role: "assistant", Content: "done right after"},
		},
	}
	agMoved, err := NewFromManifest(mMoved, ManifestOptions{
		Model:       modelMoved,
		Cwd:         t.TempDir(),
		ToolBundles: map[string][]Tool{"judge": {judgeBackend}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer agMoved.Close()
	if _, err := agMoved.Step(context.Background(), "build page"); err != nil {
		t.Fatal(err)
	}
	if len(modelMoved.reqs) != 2 {
		t.Fatalf("judge moved to after-file-write should NOT bounce at about-to-finish; got %d requests", len(modelMoved.reqs))
	}
	var sawOnWrite bool
	for _, msg := range modelMoved.reqs[1].Messages {
		if msg.Role == "tool" && msg.ToolCallID == "w1" && strings.Contains(msg.Content, "council") {
			sawOnWrite = true
		}
	}
	if !sawOnWrite {
		t.Fatalf("judge moved to after-file-write did not fire on write_file result: %+v", modelMoved.reqs[1].Messages)
	}
}

func TestJustToolsInvalidWhenMomentReportsLineNumber(t *testing.T) {
	_, err := ParseManifest([]byte("kind: agent\nname: bad\ninstructions: hi\nmodel:\n  use: fake\n  model: m1\ntools:\n  judge:\n    when: every full moon\n"), "axon.yaml", nil, "")
	if err == nil {
		t.Fatal("expected error for unknown tool when moment")
	}
	if !strings.Contains(err.Error(), "line 9") || !strings.Contains(err.Error(), "every full moon") {
		t.Fatalf("err = %q, want line 9 and 'every full moon'", err.Error())
	}
}
