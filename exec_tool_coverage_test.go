package axon

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// toolHarness drives execTool the way the loop does: the call is recorded,
// run, and its result appended, so the per-run counters see it.
type toolHarness struct {
	t   *testing.T
	a   *Agent
	n   int
	out map[string]string
	err map[string]error
}

func newToolHarness(t *testing.T, names ...string) *toolHarness {
	dir := t.TempDir()
	a, err := New(Config{
		Model:        funcModel{fn: func(context.Context, Request) (*Msg, error) { return &Msg{Role: "assistant", Content: "ok"}, nil }},
		SystemPrompt: "test",
		Cwd:          dir,
		Session:      LoadOrCreateSessionAt(filepath.Join(dir, "s.json")),
	})
	if err != nil {
		t.Fatal(err)
	}
	h := &toolHarness{t: t, a: a, out: map[string]string{}, err: map[string]error{}}
	a.tools = nil
	for _, name := range names {
		name := name
		a.tools = append(a.tools, Tool{Name: name, Schema: map[string]any{"type": "object"}, Fn: func(context.Context, json.RawMessage) (string, error) {
			return h.out[name], h.err[name]
		}})
	}
	a.session.Append(Msg{Role: "user", Content: "do the work"})
	return h
}

func (h *toolHarness) call(name, args string) Msg {
	h.n++
	return h.callID(fmt.Sprintf("t%d", h.n), name, args)
}

func (h *toolHarness) callID(id, name, args string) Msg {
	tc := ToolCall{ID: id, Type: "function"}
	tc.Function.Name, tc.Function.Arguments = name, args
	h.a.session.Append(Msg{Role: "assistant", ToolCalls: []ToolCall{tc}})
	m, _ := h.a.execTool(context.Background(), tc)
	h.a.session.Append(m)
	return m
}

func (h *toolHarness) expect(m Msg, want string) {
	h.t.Helper()
	if !strings.Contains(m.Content, want) {
		h.t.Errorf("want %q in:\n%s", want, m.Content)
	}
}

func TestExecToolNotesWithCouncil(t *testing.T) {
	h := newToolHarness(t, "screenshot", toolExec, "council")
	h.out[toolExec] = "exit_code: 1\nFAIL"
	h.call(toolExec, `{"command":"go test ./a"}`)
	h.call(toolExec, `{"command":"go test ./b"}`)
	h.expect(h.call(toolExec, `{"command":"go test ./c"}`), "3 consecutive test/command failures")

	h.out["council"] = "PASS looks right"
	h.call("council", `{"prompt":"review","artifacts":["shot.png"]}`)
	if args := h.a.session.Messages[len(h.a.session.Messages)-2].ToolCalls[0].Function.Arguments; !strings.Contains(args, "judges") {
		t.Errorf("routed council args were not persisted on the call: %s", args)
	}

	h.out[toolExec] = "exit_code: 0\nok"
	for i := 1; i < 8; i++ {
		h.call(toolExec, fmt.Sprintf(`{"command":"echo %d"}`, i))
	}
	h.expect(h.call(toolExec, `{"command":"echo 8"}`), "ask council for the exact fix")

	h.out["screenshot"] = `{"problems":["TypeError"]}`
	h.expect(h.call("screenshot", `{"target":"b1"}`), "fix those errors first")
	h.expect(h.call("screenshot", `{"target":"b2"}`), "2+ consecutive screenshots")
	h.out["screenshot"] = "{\"problems\":[]}\n[image attached above — do not call view_image on it]"
	m := h.call("screenshot", `{"target":"ok"}`)
	h.expect(m, "Check it yourself first")

	for i := 0; i < 9; i++ {
		h.call("council", fmt.Sprintf(`{"prompt":"again-%d"}`, i))
	}
	h.expect(h.call("council", `{"prompt":"over"}`), "council budget reached (10 reviews")
}

func TestExecToolVisualRunWidensTheCouncilBudget(t *testing.T) {
	h := newToolHarness(t, "council", toolWrite)
	h.out[toolWrite], h.out["council"] = "written", "PASS"
	h.call(toolWrite, `{"path":"index.html","content":"<h1>x</h1>"}`)
	if h.a.councilBudget() != 16 || h.a.brotherBudget() != 20 {
		t.Fatalf("visual budgets = %d/%d", h.a.councilBudget(), h.a.brotherBudget())
	}
	h.call("council", `{"prompt":"one"}`)
	h.call("council", `{"prompt":"two"}`)
	h.expect(h.call("council", `{"prompt":"three"}`), "council review #3")
}

func TestAgentSettersAndCounters(t *testing.T) {
	h := newToolHarness(t, "council")
	a := h.a
	if !a.hasTool("council") || a.hasTool("brother") {
		t.Error("hasTool")
	}
	a.SetPrunerModel(nil)
	a.SetPruneMode("bogus")
	a.SetPruneMode(PruneLow)
	if a.settings.Pruner.Mode != PruneLow {
		t.Error("valid prune mode not applied")
	}
	a.SetContextLimit(-1)
	a.SetContextLimit(5)
	if *a.settings.Model.ContextLimit != 5 {
		t.Error("context limit not applied")
	}
	m := funcModel{fn: func(context.Context, Request) (*Msg, error) { return nil, nil }}
	a.SetExplorerModel(m)
	if len(a.explorers) != 1 {
		t.Error("explorer not set")
	}
	a.SetExplorerModel(nil)
	if len(a.explorers) != 0 {
		t.Error("explorer not removed")
	}
	for _, x := range []*Agent{{}, {session: &Session{}}} {
		if x.consecutiveBashFailCount()+x.consecutiveBashProbeCount()+x.consecutiveBrokenShotCount()+x.councilCount()+x.runShotCount()+x.cleanShotCount()+x.judgeCount(isBrotherTool) != 0 || x.visualRun() {
			t.Error("no session or no run counts nothing")
		}
	}
	if isShellFileRead(json.RawMessage(`{`)) || isShellFileRead(json.RawMessage(`{"command":"go test ./... | grep -n x"}`)) {
		t.Error("isShellFileRead")
	}
	// A judge consultation ends the streaks.
	h.out["council"] = "PASS"
	h.a.session.Append(Msg{Role: "tool", ToolName: toolExec, Content: "exit_code: 1"})
	h.a.session.Append(Msg{Role: "tool", ToolName: "screenshot", Content: `{"problems":["x"]}`})
	h.call("council", `{"prompt":"p"}`)
	if a.consecutiveBashFailCount() != 0 || a.consecutiveBrokenShotCount() != 0 {
		t.Error("council should reset the streaks")
	}
	h.a.session.Append(Msg{Role: "tool", ToolName: toolExec, Content: "no code"})
	h.a.session.Append(Msg{Role: "tool", ToolName: "screenshot", Content: "no problems field"})
	if a.consecutiveBashFailCount() != 0 || a.consecutiveBrokenShotCount() != 0 {
		t.Error("results without a verdict are not failures")
	}
}
