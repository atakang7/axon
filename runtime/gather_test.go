package axon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func calls(names ...string) []ToolCall {
	out := make([]ToolCall, len(names))
	for i, n := range names {
		out[i].ID = fmt.Sprintf("c%d", i)
		out[i].Function.Name = n
		out[i].Function.Arguments = "{}"
	}
	return out
}

// A write between reads is a barrier: "write X, then read X" in one reply must
// still read the new contents.
func TestToolGroupsBatchReadsButBarrierAtMutations(t *testing.T) {
	groups := toolGroups(calls(toolRead, toolSearch, toolWrite, toolRead, toolExec, toolExec))
	var sizes []int
	for _, g := range groups {
		sizes = append(sizes, len(g))
	}
	if fmt.Sprint(sizes) != "[2 1 1 1 1]" {
		t.Fatalf("group sizes %v", sizes)
	}
}

func TestReadOnlyCallsRunConcurrentlyAndKeepOrder(t *testing.T) {
	cfg := noToolsConfig(t)
	started := make(chan string, 2)
	release := make(chan struct{})
	wait := func(name string) func(context.Context, json.RawMessage) (string, error) {
		return func(context.Context, json.RawMessage) (string, error) {
			started <- name
			select {
			case <-release:
			case <-time.After(5 * time.Second):
				return "", fmt.Errorf("%s ran alone: calls were serialized", name)
			}
			return name + "-result", nil
		}
	}
	cfg.Tools = []Tool{fnTool("lookup_a", wait("read")), fnTool("lookup_b", wait("search"))}
	go func() {
		<-started
		<-started
		close(release)
	}()
	concurrentTools["lookup_a"], concurrentTools["lookup_b"] = true, true
	defer delete(concurrentTools, "lookup_a")
	defer delete(concurrentTools, "lookup_b")
	cfg.Model = newQueueModel(scriptedReply{msg: &Msg{Role: "assistant", ToolCalls: calls("lookup_a", "lookup_b")}}, scriptedReply{msg: finalMsg("ok")})
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, err := a.Step(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	var results []string
	for _, m := range a.session.Messages {
		if m.Role == "tool" {
			results = append(results, m.Content)
		}
	}
	if len(results) != 2 || !strings.HasSuffix(results[0], "read-result") || !strings.HasSuffix(results[1], "search-result") {
		t.Fatalf("results out of call order: %q", results)
	}
}

func TestReadFilesBatchReturnsEveryFileAndReportsFailuresInPlace(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("alpha\nbeta\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "b.txt"), []byte("one\ntwo\nthree\n"), 0o644)
	tool := ReadTool(newFakeWorkspace(dir), testLimits())
	out, err := tool.Fn(context.Background(), mustJSON(t, map[string]any{"files": []map[string]any{
		{"path": "a.txt", "mode": "full"},
		{"path": "missing.txt"},
		{"path": "b.txt", "offset": 2, "limit": 1},
	}}))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"=== a.txt ===", "alpha", "=== missing.txt ===", "[error:", "=== b.txt (from line 2) ===", "2\ttwo"} {
		if !strings.Contains(out, want) {
			t.Fatalf("batch read missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "three") {
		t.Fatalf("per-file limit ignored:\n%s", out)
	}
	if _, err := tool.Fn(context.Background(), mustJSON(t, map[string]any{"path": "a.txt", "files": []map[string]any{{"path": "b.txt"}}})); err == nil {
		t.Fatal("path and files together accepted")
	}
}

func TestToolGroupsBrotherBesideReads(t *testing.T) {
	call := func(n string) ToolCall { var c ToolCall; c.Function.Name = n; return c }
	g := toolGroups([]ToolCall{call("brother"), call(toolRead), call(toolGlob), call("edit"), call(toolRead)})
	if len(g) != 3 || len(g[0]) != 3 {
		t.Fatalf("groups = %d, first = %d; want brother+reads together, then edit, then read", len(g), len(g[0]))
	}
}

func TestResultsThatArriveTogetherAreAllSavedBeforeAnyIsShown(t *testing.T) {
	cfg := noToolsConfig(t)
	say := func(s string) func(context.Context, json.RawMessage) (string, error) {
		return func(context.Context, json.RawMessage) (string, error) { return s, nil }
	}
	cfg.Tools = []Tool{fnTool("lookup_a", say("first-result")), fnTool("lookup_b", say("second-result"))}
	concurrentTools["lookup_a"], concurrentTools["lookup_b"] = true, true
	defer delete(concurrentTools, "lookup_a")
	defer delete(concurrentTools, "lookup_b")
	cfg.Model = newQueueModel(scriptedReply{msg: &Msg{Role: "assistant", ToolCalls: calls("lookup_a", "lookup_b")}}, scriptedReply{msg: finalMsg("ok")})
	var a *Agent
	var shown []string
	cfg.OnEvent = func(_ context.Context, e Event) {
		if e.Kind != KindToolResult {
			return
		}
		shown = append(shown, e.Tool.Name+"="+e.Tool.Result)
		saved, err := os.ReadFile(a.session.Path())
		if err != nil || !strings.Contains(string(saved), "first-result") || !strings.Contains(string(saved), "second-result") {
			t.Errorf("%s was shown before both results were saved (%v)", e.Tool.Name, err)
		}
	}
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, err := a.Step(context.Background(), "go"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(shown, " "); got != "lookup_a=first-result lookup_b=second-result" {
		t.Fatalf("shown %q", got)
	}
}
