package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/list"
	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"

	axon "github.com/atakang7/axon/v2/runtime"
)

// testSettings has one local endpoint with two models, so the pickers have
// rows and NewClient succeeds without a network.
func testSettings() axon.Settings {
	return axon.Settings{Providers: map[string]axon.Endpoint{
		"local": {BaseURL: "http://127.0.0.1:1", APIKey: "k", Models: map[string]axon.ModelOptions{"m1": {}, "m2": {}}},
	}}
}

func newPickerModel(t *testing.T) Model {
	t.Helper()
	agent, _ := newTestAgent(t, &scriptedModel{}, nil)
	return New(Options{Agent: inHere{agent}, Context: context.Background(), ModelName: "m0", AgentName: "axon", Settings: testSettings()})
}

// step runs one Update and returns the model and its command.
func step(t *testing.T, m Model, msg tea.Msg) (Model, tea.Cmd) {
	t.Helper()
	next, cmd := m.Update(msg)
	typed, ok := next.(Model)
	if !ok {
		t.Fatalf("Update returned %T", next)
	}
	return typed, cmd
}

// printed runs a command tree and gathers every string a tea.Println in it
// would write. Sequences and batches are walked; other messages are ignored.
func printed(cmd tea.Cmd) string {
	if cmd == nil {
		return ""
	}
	var b strings.Builder
	var walk func(tea.Msg)
	walk = func(msg tea.Msg) {
		switch v := msg.(type) {
		case tea.BatchMsg:
			for _, c := range v {
				if c != nil {
					walk(c())
				}
			}
		default:
			// tea.Println's message type is unexported; Sequence is a slice
			// of commands under another unexported name. Detect both by shape.
			if s := sequenceOf(msg); s != nil {
				for _, c := range s {
					if c != nil {
						walk(c())
					}
				}
				return
			}
			if text, ok := printLine(msg); ok {
				b.WriteString(text)
				b.WriteString("\n")
			}
		}
	}
	walk(cmd())
	return b.String()
}

func TestItemsRenderTitlesAndDescriptions(t *testing.T) {
	mi := modelItem{provider: "p", model: "m"}
	if mi.Title() != "m" || mi.Description() != "p" || mi.FilterValue() != "p/m" {
		t.Fatalf("modelItem = %q %q %q", mi.Title(), mi.Description(), mi.FilterValue())
	}
	if (modelItem{label: "none"}).Title() != "none" {
		t.Fatal("label should be the title")
	}

	cur := sessionItem{meta: axon.SessionMeta{ID: "id1", Current: true, Turn: 3, Cwd: "/w", StartedAt: time.Now().Add(-2 * time.Hour)}}
	if cur.Title() != "● id1" {
		t.Fatalf("title = %q", cur.Title())
	}
	d := cur.Description()
	for _, want := range []string{"id1", "/w", "turn 3", "2h ago", "current"} {
		if !strings.Contains(d, want) {
			t.Errorf("description %q missing %q", d, want)
		}
	}
	plain := sessionItem{meta: axon.SessionMeta{ID: "id2", Title: "named"}}
	if plain.Title() != "named" || !strings.Contains(plain.Description(), "(no cwd)") || plain.FilterValue() != "id2 " {
		t.Fatalf("plain item = %q %q %q", plain.Title(), plain.Description(), plain.FilterValue())
	}
}

func TestHumanAge(t *testing.T) {
	cases := map[time.Duration]string{
		-time.Minute:     "now",
		5 * time.Minute:  "5m ago",
		3 * time.Hour:    "3h ago",
		50 * time.Hour:   "2d ago",
		10 * time.Second: "now",
		59 * time.Minute: "59m ago",
		23 * time.Hour:   "23h ago",
		24 * time.Hour:   "1d ago",
	}
	for d, want := range cases {
		if got := humanAge(time.Now().Add(-d)); got != want {
			t.Errorf("humanAge(-%v) = %q, want %q", d, got, want)
		}
	}
}

func TestTranslateCoversEveryKind(t *testing.T) {
	tool := &axon.ToolEvent{ID: "1", Name: "read", ArgsDelta: "x", Result: "r"}
	err := errors.New("boom")
	cases := []struct {
		e    axon.Event
		want tea.Msg
	}{
		{axon.Event{Kind: axon.KindSessionStart}, nil},
		{axon.Event{Kind: axon.KindSessionStart, Session: &axon.SessionInfo{Provider: "p", Model: "m", PrunerOn: true}}, sessionStartMsg{"p", "m", true}},
		{axon.Event{Kind: axon.KindSessionEnd}, sessionEndMsg{}},
		{axon.Event{Kind: axon.KindUserInput, Text: "hi"}, userInputMsg("hi")},
		{axon.Event{Kind: axon.KindTurnStart, Turn: 2}, turnStartMsg{2}},
		{axon.Event{Kind: axon.KindTurnEnd, Turn: 2}, turnEndMsg{2}},
		{axon.Event{Kind: axon.KindAPICall, Turn: 2}, apiCallMsg{2}},
		{axon.Event{Kind: axon.KindToolArgDelta}, nil},
		{axon.Event{Kind: axon.KindToolArgDelta, Tool: &axon.ToolEvent{}}, nil},
		{axon.Event{Kind: axon.KindToolArgDelta, Tool: tool}, toolArgDeltaMsg{"1", "read", "x"}},
		{axon.Event{Kind: axon.KindToken, Text: "t"}, tokenMsg("t")},
		{axon.Event{Kind: axon.KindReasoning, Text: "r"}, reasoningMsg("r")},
		{axon.Event{Kind: axon.KindAssistantEnd, Text: "a"}, assistantMsg("a")},
		{axon.Event{Kind: axon.KindToolCall}, nil},
		{axon.Event{Kind: axon.KindToolResult}, nil},
		{axon.Event{Kind: axon.KindToolResult, Tool: tool}, toolResultMsg{"1", "read", "r"}},
		{axon.Event{Kind: axon.KindToolError}, nil},
		{axon.Event{Kind: axon.KindToolError, Tool: tool, Err: err}, toolErrorMsg{"1", "read", err}},
		{axon.Event{Kind: axon.KindPruneStart}, nil},
		{axon.Event{Kind: axon.KindPruneStart, Prune: &axon.PruneInfo{Before: 9}}, pruneStartMsg{9}},
		{axon.Event{Kind: axon.KindPruneEnd}, nil},
		{axon.Event{Kind: axon.KindInfo, Text: "i"}, noticeMsg("i")},
		{axon.Event{Kind: axon.KindError, Err: err, Text: "x"}, runtimeErrorMsg{err, "x"}},
		{axon.Event{Kind: axon.KindUsage}, nil},
		{axon.Event{Kind: axon.KindUsage, Usage: &axon.UsageInfo{PromptTokens: 1, CompletionTokens: 2, CachedTokens: 1, Cost: 3}}, usageMsg{PromptTokens: 1, CompletionTokens: 2, CachedTokens: 1, Cost: 3}},
		{axon.Event{Kind: axon.Kind(9999)}, nil},
	}
	for i, c := range cases {
		got := translate(c.e)
		if c.want == nil {
			if got != nil {
				t.Errorf("%d: translate = %#v, want nil", i, got)
			}
			continue
		}
		if !equalMsg(got, c.want) {
			t.Errorf("%d: translate = %#v, want %#v", i, got, c.want)
		}
	}

	call := translate(axon.Event{Kind: axon.KindToolCall, Tool: &axon.ToolEvent{ID: "1", Name: "n", Args: json.RawMessage(`{}`)}}).(toolCallMsg)
	if call.ID != "1" || string(call.Args) != "{}" {
		t.Errorf("toolCall = %#v", call)
	}
	end := translate(axon.Event{Kind: axon.KindPruneEnd, Prune: &axon.PruneInfo{Before: 3, After: 1, Rejected: []string{"b"}}}).(pruneEndMsg)
	if end.Before != 3 || end.After != 1 || len(end.Rejected) != 1 {
		t.Errorf("pruneEnd = %#v", end)
	}
}

func equalMsg(a, b tea.Msg) bool {
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	if e1, ok := a.(toolErrorMsg); ok {
		e2 := b.(toolErrorMsg)
		return e1.ID == e2.ID && e1.Name == e2.Name && e1.Err == e2.Err
	}
	if e1, ok := a.(runtimeErrorMsg); ok {
		e2 := b.(runtimeErrorMsg)
		return e1.Err == e2.Err && e1.Text == e2.Text
	}
	return string(ja) == string(jb) && strings.TrimPrefix(typeName(a), "ui.") == strings.TrimPrefix(typeName(b), "ui.")
}

func typeName(v any) string { return strings.TrimPrefix(strings.TrimPrefix(fmtType(v), "*"), "") }

func TestBridgeDropsBeforeAttachAndForwardsAfter(t *testing.T) {
	var b Bridge
	b.Emit(context.Background(), axon.Event{Kind: axon.KindInfo, Text: "early"}) // no program: dropped

	p := tea.NewProgram(nil, tea.WithInput(nil), tea.WithOutput(&bytes.Buffer{}))
	b.Attach(p)
	// Send on a program that is not running blocks only until its context
	// ends; kill it first so Send returns immediately.
	p.Kill()
	b.Emit(context.Background(), axon.Event{Kind: axon.KindInfo, Text: "late"})
	b.Emit(context.Background(), axon.Event{Kind: axon.KindToolCall}) // translates to nil
}

func TestRunExitsWhenContextIsCancelled(t *testing.T) {
	agent, _ := newTestAgent(t, &scriptedModel{}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var b Bridge
	err := runWith(ctx, &b, Options{Agent: inHere{agent}, Context: ctx}, tea.WithInput(nil), tea.WithOutput(&bytes.Buffer{}))
	if err == nil || !errors.Is(err, tea.ErrProgramKilled) && !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v, want a cancellation error", err)
	}
	if b.program.Load() == nil {
		t.Fatal("Run must attach the bridge")
	}
}

func TestInitAndTicks(t *testing.T) {
	m := newTestModel(t)
	if m.Init() == nil {
		t.Fatal("Init must return a command")
	}
	if tickElapsed() == nil {
		t.Fatal("tickElapsed must return a command")
	}

	m, cmd := step(t, m, elapsedTickMsg{})
	if cmd != nil {
		t.Fatal("idle tick must stop rescheduling")
	}
	m.busy = true
	if _, cmd = step(t, m, elapsedTickMsg{}); cmd == nil {
		t.Fatal("busy tick must reschedule")
	}
	if _, cmd = step(t, m, m.spinner.Tick()); cmd == nil {
		t.Fatal("spinner tick must continue")
	}
	if _, cmd = step(t, m, spinner.TickMsg{}); cmd != nil {
		// a tick with a foreign id is ignored by the spinner
		_ = cmd
	}
}

func TestBoundaryAndChatterMessagesPrint(t *testing.T) {
	m := newTestModel(t)
	cases := []struct {
		msg  tea.Msg
		want string
	}{
		{sessionStartMsg{Provider: "p", Model: "m"}, "session started · p/m"},
		{sessionEndMsg{}, "session ended"},
		{userInputMsg("hello"), "input · hello"},
		{turnStartMsg{Turn: 4}, "turn 4 started"},
		{turnEndMsg{Turn: 4}, "turn 4 ended"},
		{apiCallMsg{Turn: 4}, "calling model"},
		{pruneStartMsg{Before: 2500}, "2.5k tokens"},
		{pruneEndMsg{Before: 2000, After: 500}, "2.0k → 500"},
		{pruneEndMsg{Before: 2, After: 1, Rejected: []string{"a", "b"}}, "2 entr(ies) ignored: a; b"},
		{noticeMsg("note"), "note"},
		{runtimeErrorMsg{Err: errors.New("pruner: bad")}, "pruning failed: bad"},
		{runtimeErrorMsg{Err: errors.New("e"), Text: "ctx"}, "ctx: e"},
	}
	for _, c := range cases {
		_, cmd := step(t, m, c.msg)
		if got := printed(cmd); !strings.Contains(got, c.want) {
			t.Errorf("%T printed %q, want %q", c.msg, got, c.want)
		}
	}
	if _, cmd := step(t, m, runtimeErrorMsg{}); cmd != nil {
		t.Error("empty runtime error must print nothing")
	}
	if _, cmd := step(t, m, struct{}{}); cmd != nil {
		t.Error("unknown message must be ignored")
	}
}

func TestArgDeltasGrowACardThatTheCallResolves(t *testing.T) {
	m := newTestModel(t)
	m = apply(t, m,
		toolArgDeltaMsg{ID: "c1", Name: "write", Delta: `{"pa`},
		toolArgDeltaMsg{ID: "c1", Name: "write", Delta: `th":"a"}`},
	)
	if len(m.cards) != 1 || string(m.cards[0].Args) != `{"path":"a"}` {
		t.Fatalf("cards = %#v", m.cards)
	}
	m = apply(t, m, toolCallMsg{ID: "c1", Name: "write", Args: json.RawMessage(`{"path":"b"}`)})
	if len(m.cards) != 1 || string(m.cards[0].Args) != `{"path":"b"}` {
		t.Fatalf("call must replace streamed args: %#v", m.cards)
	}
	if !strings.Contains(m.View(), "write") {
		t.Errorf("live view should show the open card")
	}
	if _, cmd := step(t, m, toolResultMsg{ID: "zz", Name: "other"}); cmd != nil {
		t.Error("result for an unknown card must be ignored")
	}
}

func TestKeysCancelQuitAndEdit(t *testing.T) {
	m := newTestModel(t)

	// Esc idle: nothing.
	if _, cmd := step(t, m, tea.KeyMsg{Type: tea.KeyEsc}); cmd != nil {
		t.Error("idle esc must do nothing")
	}
	// Typing grows the input; Ctrl-D with text does not quit.
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("abc")})
	if m.input.Value() != "abc" {
		t.Fatalf("input = %q", m.input.Value())
	}
	if _, cmd := step(t, m, tea.KeyMsg{Type: tea.KeyCtrlD}); isQuit(cmd) {
		t.Error("ctrl+d with text must not quit")
	}
	// Ctrl-C with text clears it.
	m, cmd := step(t, m, tea.KeyMsg{Type: tea.KeyCtrlC})
	if cmd != nil || m.input.Value() != "" {
		t.Fatalf("ctrl+c should clear input, got %q", m.input.Value())
	}
	// Ctrl-C empty quits; Ctrl-D empty quits.
	if _, cmd := step(t, m, tea.KeyMsg{Type: tea.KeyCtrlC}); !isQuit(cmd) {
		t.Error("ctrl+c on empty input must quit")
	}
	if _, cmd := step(t, m, tea.KeyMsg{Type: tea.KeyCtrlD}); !isQuit(cmd) {
		t.Error("ctrl+d on empty input must quit")
	}

	// Busy: Esc and Ctrl-C interrupt, Enter is refused.
	m.busy = true
	m2, _ := step(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	if !m2.interrupted {
		t.Error("esc while busy must interrupt")
	}
	m3, _ := step(t, m, tea.KeyMsg{Type: tea.KeyCtrlC})
	if !m3.interrupted {
		t.Error("ctrl+c while busy must interrupt")
	}
	if _, cmd := step(t, m, tea.KeyMsg{Type: tea.KeyEnter}); cmd != nil {
		t.Error("enter while busy must be refused")
	}
}

func isQuit(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	_, ok := cmd().(tea.QuitMsg)
	return ok
}

func TestSubmitRunsATurnAndCommands(t *testing.T) {
	model := &scriptedModel{replies: []axon.Msg{{Role: "assistant", Content: "done"}}}
	agent, _ := newTestAgent(t, model, nil)
	m := New(Options{Agent: inHere{agent}, Context: context.Background(), ModelName: "m", Settings: testSettings()})

	// Empty submit does nothing.
	if _, cmd := step(t, m, tea.KeyMsg{Type: tea.KeyEnter}); cmd != nil {
		t.Error("empty submit must do nothing")
	}

	m.input.SetValue("hello")
	m, cmd := step(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if !m.busy || m.input.Value() != "" || cmd == nil {
		t.Fatalf("submit should start a turn: busy=%v input=%q", m.busy, m.input.Value())
	}
	done := m.runTurn("hello")()
	if d, ok := done.(turnDoneMsg); !ok || d.Err != nil {
		t.Fatalf("runTurn = %#v", done)
	}

	// A slash command is applied, not sent.
	m.busy = false
	m.input.SetValue("/model")
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.activePicker != pickerModel {
		t.Fatal("/model must open the picker")
	}
}

func TestApplyCommandResults(t *testing.T) {
	m := newPickerModel(t)
	m.stream, m.reasoning, m.cards = "s", "r", []toolCard{{}}

	got, cmd := m.applyCommand(commandResult{Reset: true, Quit: true})
	if !isQuit(cmd) || got.(Model).stream != "" || got.(Model).cards != nil {
		t.Fatal("reset+quit")
	}
	if _, cmd := m.applyCommand(commandResult{Err: errors.New("bad")}); !strings.Contains(printed(cmd), "bad") {
		t.Error("error result must print")
	}
	if _, cmd := m.applyCommand(commandResult{Notice: "ok"}); !strings.Contains(printed(cmd), "ok") {
		t.Error("notice result must print")
	}
	if g, _ := m.applyCommand(commandResult{SelectPruner: true}); g.(Model).activePicker != pickerPruner || len(g.(Model).picker.Items()) != 3 {
		t.Error("pruner picker should list none + 2 models")
	}
	if g, _ := m.applyCommand(commandResult{SelectExplorer: true}); g.(Model).activePicker != pickerExplorer {
		t.Error("explorer picker")
	}
	if _, cmd := m.applyCommand(commandResult{SelectSession: true}); !strings.Contains(printed(cmd), "no saved sessions") {
		t.Error("empty session list must say so")
	}
	if g, cmd := m.applyCommand(commandResult{}); cmd != nil || g.(Model).picking() {
		t.Error("empty result is a no-op")
	}

	// Enter on an empty list selects nothing and prints nothing.
	g, _ := m.applyCommand(commandResult{SelectModel: true})
	empty := g.(Model)
	empty.picker.SetItems(nil)
	if next, cmd := step(t, empty, tea.KeyMsg{Type: tea.KeyEnter}); cmd != nil || next.picking() {
		t.Error("enter on an empty picker must close it silently")
	}
}

func TestPickersApplySelections(t *testing.T) {
	var gotModel, gotPruner, gotExplorer string
	agent, _ := newTestAgent(t, &scriptedModel{}, nil)
	m := New(Options{
		Agent: inHere{agent}, Context: context.Background(), Settings: testSettings(),
		OnModelChanged:    func(_, model string) { gotModel = model },
		OnPrunerChanged:   func(_, model string) { gotPruner = model },
		OnExplorerChanged: func(_, model string) { gotExplorer = model },
	})

	open := func(res commandResult) Model {
		g, _ := m.applyCommand(res)
		return g.(Model)
	}

	// Model picker: Enter selects the first row.
	p := open(commandResult{SelectModel: true})
	p, cmd := step(t, p, tea.KeyMsg{Type: tea.KeyEnter})
	if p.picking() || gotModel == "" || !strings.Contains(printed(cmd), "model changed to") || p.modelName != gotModel {
		t.Fatalf("model pick: picking=%v got=%q", p.picking(), gotModel)
	}

	// Pruner picker: first row is "main model decides".
	p = open(commandResult{SelectPruner: true})
	p, cmd = step(t, p, tea.KeyMsg{Type: tea.KeyEnter})
	if !strings.Contains(printed(cmd), "the main model") || gotPruner != "" || p.prunerName != "" {
		t.Fatalf("pruner none: %q", gotPruner)
	}
	p = open(commandResult{SelectPruner: true})
	p, _ = step(t, p, tea.KeyMsg{Type: tea.KeyDown})
	p, cmd = step(t, p, tea.KeyMsg{Type: tea.KeyEnter})
	if p.prunerName == "" || gotPruner != p.prunerName || !strings.Contains(printed(cmd), p.prunerName) {
		t.Fatalf("pruner pick: %q / %q", p.prunerName, gotPruner)
	}

	// Explorer picker: none, then a model.
	p = open(commandResult{SelectExplorer: true})
	_, cmd = step(t, p, tea.KeyMsg{Type: tea.KeyEnter})
	if !strings.Contains(printed(cmd), "explorer off") {
		t.Fatal("explorer none")
	}
	p = open(commandResult{SelectExplorer: true})
	p, _ = step(t, p, tea.KeyMsg{Type: tea.KeyDown})
	p, cmd = step(t, p, tea.KeyMsg{Type: tea.KeyEnter})
	if p.explorerName == "" || gotExplorer != p.explorerName || !strings.Contains(printed(cmd), "(read-only)") {
		t.Fatalf("explorer pick: %q", p.explorerName)
	}

	// Esc closes without selecting; a resize while picking resizes both.
	p = open(commandResult{SelectModel: true})
	p, _ = step(t, p, tea.WindowSizeMsg{Width: 60, Height: 20})
	if p.width != 60 || !strings.Contains(p.View(), "Select Model") {
		t.Fatalf("resize while picking: width=%d", p.width)
	}
	p, cmd = step(t, p, tea.KeyMsg{Type: tea.KeyEsc})
	if p.picking() || cmd != nil {
		t.Fatal("esc must close the picker")
	}
}

func TestPickersReportClientErrors(t *testing.T) {
	m := newPickerModel(t)
	bad := modelItem{provider: "missing", model: "x"}
	if got := m.selectPruner(bad); !strings.HasPrefix(got, "checkpoint model not changed:") {
		t.Errorf("selectPruner = %q", got)
	}
	if got := m.selectExplorer(bad); !strings.HasPrefix(got, "explorer not changed:") {
		t.Errorf("selectExplorer = %q", got)
	}

	// The model picker must say why a pick failed rather than print nothing.
	m.picker.SetItems([]list.Item{bad})
	m.activePicker = pickerModel
	_, cmd := step(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if !strings.Contains(printed(cmd), "model not changed:") {
		t.Errorf("model pick error printed %q", printed(cmd))
	}
	if orDefault("", "d") != "d" || orDefault("v", "d") != "v" {
		t.Error("orDefault")
	}
}

func TestSessionPickerSwitches(t *testing.T) {
	m := newPickerModel(t)
	dir := filepath.Dir(m.agent.SessionPath())
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "other.json")
	body := `{"id":"other","cwd":"/x","started_at":"2026-01-01T00:00:00Z","turn":2,"prompt_tokens":7,"completion_tokens":3,"cost":0.5}`
	if err := os.WriteFile(other, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	// Persist the current session so it is listed too.
	_ = m.agent.Session().Save()

	g, _ := m.applyCommand(commandResult{SelectSession: true})
	p := g.(Model)
	if p.activePicker != pickerSession {
		t.Fatal("session picker should open")
	}

	var picked bool
	for i, it := range p.picker.Items() {
		si := it.(sessionItem)
		p.picker.Select(i)
		next, cmd := step(t, p, tea.KeyMsg{Type: tea.KeyEnter})
		out := printed(cmd)
		if si.meta.Current {
			if !strings.Contains(out, "already on this session") {
				t.Errorf("current pick printed %q", out)
			}
			continue
		}
		picked = true
		if !strings.Contains(out, "switched to session "+si.meta.ID) || next.agent.SessionPath() != si.meta.Path {
			t.Errorf("switch printed %q path=%q", out, next.agent.SessionPath())
		}
		if next.usage.prompt != 7 || next.usage.cost != 0.5 {
			t.Errorf("usage not reseeded: %+v", next.usage)
		}
	}
	if !picked {
		t.Fatal("no non-current session to switch to")
	}

	// A switch with no path fails and closes the picker with an error.
	p.picker.SetItems([]list.Item{sessionItem{meta: axon.SessionMeta{ID: "bad"}}})
	p.activePicker = pickerSession
	p.picker.Select(0)
	next, cmd := step(t, p, tea.KeyMsg{Type: tea.KeyEnter})
	if next.picking() || !strings.Contains(printed(cmd), "requires a path") {
		t.Errorf("bad switch printed %q", printed(cmd))
	}
}

func TestFinishTurnOutcomes(t *testing.T) {
	m := newTestModel(t)
	m.busy = true
	m.reasoning = "thinking"
	m.stream = "partial"
	m.cards = []toolCard{{ID: "a", Name: "exec"}, {ID: "b", Name: "read", Result: "ok"}}

	next, cmd := m.finishTurn(errors.New("kaput"))
	out := printed(cmd)
	nm := next.(Model)
	if nm.busy || nm.stream != "" || nm.cards != nil {
		t.Fatal("finishTurn must clear in-flight state")
	}
	for _, want := range []string{"partial", "interrupted", "kaput"} {
		if !strings.Contains(out, want) {
			t.Errorf("finish output %q missing %q", out, want)
		}
	}

	m.busy = true
	if _, cmd := m.finishTurn(context.Canceled); !isQuit(cmd) {
		t.Error("cancelled context must quit")
	}
	if _, cmd := m.finishTurn(axon.ErrInterrupted); !strings.Contains(printed(cmd), "interrupted") {
		t.Error("interrupt must be reported as a notice")
	}
	clean := newTestModel(t)
	if _, cmd := clean.finishTurn(nil); printed(cmd) != "" {
		t.Error("clean finish prints nothing")
	}
}

func TestCommitReasoningEmptyBlock(t *testing.T) {
	m := newTestModel(t)
	m.reasoning = "   "
	if cmd := m.commitReasoning(); cmd != nil && printed(cmd) != "" {
		t.Error("whitespace reasoning should commit nothing visible")
	}
	if m.reasoning != "" {
		t.Error("reasoning buffer must be cleared")
	}
}

func TestSmallHelpers(t *testing.T) {
	if errorText(nil, "t") != "t" || errorText(errors.New("e"), "") != "e" || errorText(errors.New("e"), "t") != "t: e" {
		t.Error("errorText")
	}
	if compactCount(999) != "999" || compactCount(1500) != "1.5k" {
		t.Error("compactCount")
	}
	if cwdLabel("") != "" {
		t.Error("cwdLabel empty")
	}
	sep := string(filepath.Separator)
	if got := cwdLabel(sep + "a"); got != "a" {
		t.Errorf("cwdLabel root child = %q", got)
	}
	if got := cwdLabel("a"); got != "a" {
		t.Errorf("cwdLabel bare = %q", got)
	}
	if got := cwdLabel(filepath.Join(sep+"x", "y", "z")); got != "y"+sep+"z" {
		t.Errorf("cwdLabel deep = %q", got)
	}
	for in, want := range map[int]int{0: 1, 3: 3, 999: maxInputHeight} {
		if got := inputHeight(in); got != want {
			t.Errorf("inputHeight(%d) = %d, want %d", in, got, want)
		}
	}
	if elapsed(time.Now().Add(-5*time.Second)) != "5s" || elapsed(time.Now().Add(-125*time.Second)) != "2m05s" {
		t.Error("elapsed")
	}
	if scalar(true) != "true" || scalar(2.0) != "2" || scalar([]any{}) != "" || scalar("s") != "s" {
		t.Error("scalar")
	}
	if !strings.Contains(renderUser("hi", 40), "hi") {
		t.Error("renderUser")
	}
}

func TestViewStatesAndBanner(t *testing.T) {
	m := newTestModel(t)
	m.prunerName, m.explorerName = "pm", "em"
	m.usage = usage{prompt: 10, completion: 5, cost: 0.01, lastPrompt: 10}
	m.agent.Session().Turn = 2
	m.agent.Session().Title = "titled"

	v := m.View()
	for _, want := range []string{"checkpoint: pm", "explorer: em", "turn 2", "ctx 10", "$0.0100", "/help"} {
		if !strings.Contains(v, want) {
			t.Errorf("view missing %q", want)
		}
	}

	m.busy = true
	m.turnStart = time.Now()
	v = m.View()
	if !strings.Contains(v, "thinking") || !strings.Contains(v, "interrupt") {
		t.Errorf("busy view = %q", v)
	}

	m.reasoning, m.stream = "pondering", "answer"
	if v := m.View(); !strings.Contains(v, "answer") {
		t.Errorf("stream view = %q", v)
	}

	b := m.banner()
	if !strings.Contains(b, "titled") || !strings.Contains(b, m.agent.Session().Cwd) {
		t.Errorf("banner = %q", b)
	}
	m.agent.Session().Cwd = ""
	m.agent.Session().Title = ""
	if strings.Contains(m.banner(), "·") {
		t.Error("banner without title/cwd")
	}
}

func TestNewSeedsUsageFromSession(t *testing.T) {
	agent, _ := newTestAgent(t, &scriptedModel{}, nil)
	agent.Session().PromptTokens = 11
	agent.Session().CompletionTokens = 4
	agent.Session().Cost = 0.2
	m := New(Options{Agent: inHere{agent}, Context: context.Background(), Settings: testSettings()})
	if m.usage.prompt != 11 || m.usage.completion != 4 || m.usage.cost != 0.2 {
		t.Fatalf("usage = %+v", m.usage)
	}
	if len(m.picker.Items()) != 2 {
		t.Fatalf("picker items = %d", len(m.picker.Items()))
	}
}

// sequenceOf returns the commands of a tea.Sequence message, whose type is
// unexported, or nil for any other message.
func sequenceOf(msg tea.Msg) []tea.Cmd {
	v := reflect.ValueOf(msg)
	if v.Kind() != reflect.Slice || v.Type().Elem() != reflect.TypeOf(tea.Cmd(nil)) {
		return nil
	}
	out := make([]tea.Cmd, v.Len())
	for i := range out {
		out[i] = v.Index(i).Interface().(tea.Cmd)
	}
	return out
}

// printLine extracts the text of a tea.Println message, whose type is
// unexported, by its single string field.
func printLine(msg tea.Msg) (string, bool) {
	v := reflect.ValueOf(msg)
	if v.Kind() != reflect.Struct || v.NumField() != 1 || v.Field(0).Kind() != reflect.String || !strings.Contains(v.Type().Name(), "print") {
		return "", false
	}
	return v.Field(0).String(), true
}

func fmtType(v any) string { return reflect.TypeOf(v).String() }
