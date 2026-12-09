package axon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func tcall(id, name, args string) ToolCall {
	tc := ToolCall{ID: id, Type: "function"}
	tc.Function.Name, tc.Function.Arguments = name, args
	return tc
}

// scriptedModel answers call i with replies[i], repeating the last.
func scriptedReplies(replies ...func(Request) (*Msg, error)) Model {
	var n atomic.Int32
	return funcModel{fn: func(_ context.Context, r Request) (*Msg, error) {
		i := int(n.Add(1)) - 1
		if i >= len(replies) {
			i = len(replies) - 1
		}
		return replies[i](r)
	}}
}

func says(text string, calls ...ToolCall) func(Request) (*Msg, error) {
	return func(Request) (*Msg, error) { return &Msg{Role: "assistant", Content: text, ToolCalls: calls}, nil }
}

func exploreAgent(t *testing.T, models ...Model) *Agent {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a\n\nconst Version = \"1.0\"\n"), 0o644)
	s := newTestSession(t)
	s.Cwd = dir
	return &Agent{session: s, settings: DefaultSettings(), explorers: models}
}

func TestExploreRecoversFactsFromProse(t *testing.T) {
	prose := "Version lives in a.go:\n```go\n3\tconst Version = \"1.0\"\n```\nAlso `package a` and `nothing like this` and `x`.\nmissing.go is absent."
	a := exploreAgent(t, scriptedReplies(says(prose)))
	out, err := a.explore(context.Background(), "where is Version?", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"answered in prose", `const Version = "1.0"`, "package a"} {
		if !strings.Contains(out, want) {
			t.Errorf("want %q in:\n%s", want, out)
		}
	}
	if facts := factsFromProse(a.session, prose); len(facts) != 2 {
		t.Errorf("only quotes found in the file survive: %+v", facts)
	}
	if factsFromProse(a.session, "  ") != nil || factsFromProse(a.session, "no files named here") != nil {
		t.Error("no prose or no files means no facts")
	}
}

func TestExploreKeepsWhereItLookedWhenNoOneReports(t *testing.T) {
	a := exploreAgent(t, scriptedReplies(
		says("", tcall("1", toolRead, `{"path":"a.go","offset":2,"limit":1}`), tcall("2", toolRead, `{"files":[{"path":"a.go"}]}`)),
		says("", tcall("3", toolSearch, `{"literal":"Version","path":"."}`), tcall("4", toolExec, `{"command":"ls"}`)),
		says(""),
	))
	out, err := a.explore(context.Background(), "q", []string{"a.go"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Where the furthest one looked") || !strings.Contains(out, "read_file") {
		t.Errorf("partial report:\n%s", out)
	}
	if _, err := a.explore(context.Background(), "again", nil); err == nil {
		t.Error("the breaker should be open")
	}
}

func TestExploreBudgetForcesTheReport(t *testing.T) {
	a := exploreAgent(t, scriptedReplies(
		says("", tcall("1", toolRead, `{"path":"a.go"}`)),
		says("", tcall("2", toolRead, `{"path":"a.go"}`)),
	))
	a.settings.Explorer.MaxRounds = 1
	var steps []string
	a.onEvent = func(_ context.Context, e Event) {
		if e.Kind == KindToolProgress {
			steps = append(steps, e.Text)
		}
	}
	if _, err := a.explore(withToolCall(context.Background(), "e1"), "q", nil); err != nil {
		t.Fatal(err) // where it looked is still returned
	}
	if !strings.Contains(strings.Join(steps, "\n"), "(failed)") {
		t.Errorf("a refused call shows as failed: %q", steps)
	}
}

func TestExploreRejectsABadReportThenAcceptsOne(t *testing.T) {
	good := `{"facts":[{"path":"a.go","start_line":"3","end_line":3,"quote":"const Version = \"1.0\"","claim":"sets it"}],"not_found":[{"what":"tests","searched":"."}]}`
	a := exploreAgent(t, scriptedReplies(
		says("", tcall("1", toolReport, `{"facts":"nope"}`)),
		says("", tcall("2", toolReport, good)),
	))
	out, err := a.explore(context.Background(), "q", nil)
	if err != nil || !strings.Contains(out, "sets it") {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestExploreErrorsAndTheTool(t *testing.T) {
	failing := scriptedReplies(func(Request) (*Msg, error) { return nil, errors.New("model down") })
	a := exploreAgent(t, failing)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.explore(ctx, "q", nil); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
	if _, err := (&Agent{}).explore(context.Background(), "q", nil); err == nil {
		t.Error("no explorer")
	}
	var stopped error = &exploreStopped{err: context.DeadlineExceeded}
	if !errors.Is(stopped, context.DeadlineExceeded) {
		t.Error("Unwrap")
	}

	b := exploreAgent(t, scriptedReplies(says("", tcall("1", toolReport, `{"facts":[]}`))))
	tool := b.exploreTool()
	if _, err := tool.Fn(context.Background(), json.RawMessage(`{`)); err == nil {
		t.Error("bad json")
	}
	if _, err := tool.Fn(context.Background(), json.RawMessage(`{"question":"  "}`)); err == nil {
		t.Error("empty question")
	}
	if _, err := tool.Fn(context.Background(), json.RawMessage(`{"question":"what?","paths":["a.go"]}`)); err != nil {
		t.Error(err)
	}
	if got := exploreStep(tcall("x", "other", `{"a":1}`)); !strings.HasPrefix(got, "other ") {
		t.Errorf("exploreStep = %q", got)
	}
}
