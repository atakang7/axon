package tracefile_test

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/coding/costmap"
	"github.com/atakang7/axon/v2/coding/timemap"
	"github.com/atakang7/axon/v2/internal/tracefile"
	axon "github.com/atakang7/axon/v2/runtime"
)

var start = time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)

func at(ms int) time.Time { return start.Add(time.Duration(ms) * time.Millisecond) }

func says(role, text string) []map[string]any {
	return []map[string]any{{"role": role, "parts": []map[string]any{{"type": "text", "content": text}}}}
}

// aTurn is a turn of 10 s in the order spans are written: a model call (1 s
// waiting, 2 s thinking, 1 s on arguments), a tool (3 s) with a model call of
// its own, a model call that fails at once, its retry (1 s waiting, 2 s
// writing), and a title beside them.
func aTurn() []axon.Span {
	span := func(id, parent, op string, from, to int, attributes map[string]any) axon.Span {
		attributes["gen_ai.operation.name"] = op
		attributes["gen_ai.conversation.id"] = "s1"
		attributes["axon.turn"] = 1
		return axon.Span{
			TraceID: "t", SpanID: id, ParentID: parent, Name: op, Start: at(from), End: at(to),
			Resource:   map[string]string{"service.version": "v1", "process.working_directory": "/work"},
			Attributes: attributes,
		}
	}
	call := func(role string, cost float64, text string, ms ...int) map[string]any {
		a := map[string]any{
			"axon.role": role, "gen_ai.request.model": "m1", "gen_ai.provider.name": "p", "axon.cost": cost,
			"gen_ai.usage.input_tokens": 100, "gen_ai.usage.output_tokens": 10, "gen_ai.usage.cache_read.input_tokens": 50,
			"gen_ai.output.messages": says("assistant", text),
		}
		for i, key := range []string{"axon.wait_ms", "axon.think_ms", "axon.text_ms", "axon.args_ms"}[:len(ms)] {
			a[key] = ms[i]
		}
		return a
	}
	failed := span("c2", "turn", "chat", 7000, 7000, map[string]any{"axon.role": "main", "gen_ai.request.model": "m1"})
	failed.Error = "502"
	turn := span("turn", "elsewhere", "invoke_agent", 0, 10000, map[string]any{"gen_ai.input.messages": says("user", "fix it")})
	turn.Events = []axon.SpanEvent{{Time: at(7000), Name: "axon.info", Attributes: map[string]any{"text": "stopped without acting; nudging"}}}
	return []axon.Span{
		span("title", "turn", "chat", 100, 2000, call("title", 0.5, "Fix the thing")),
		span("c1", "turn", "chat", 0, 4000, call("main", 0.25, "", 1000, 2000, 0, 1000)),
		span("inner", "tool", "chat", 4500, 5000, call("explorer", 0.125, "found")),
		span("tool", "turn", "execute_tool", 4000, 7000, map[string]any{
			"gen_ai.tool.name": "bash", "gen_ai.tool.call.id": "x", "gen_ai.tool.call.arguments": `{"command":"ls"}`, "gen_ai.tool.call.result": "a.txt",
		}),
		failed,
		span("c3", "turn", "chat", 7000, 10000, call("main", 0.25, "done", 1000, 0, 2000)),
		turn,
	}
}

func write(t *testing.T, spans []axon.Span) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "trace.jsonl")
	var lines []byte
	for _, s := range spans {
		b, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(append(lines, b...), '\n')
	}
	if err := os.WriteFile(path, lines, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestMapsReadSpans(t *testing.T) {
	path := write(t, aTurn())

	cost, err := costmap.Parse(path)
	if err != nil {
		t.Fatal(err)
	}
	if cost.Totals.Cost != 1.125 || cost.Totals.Requests != 2 || cost.Model != "m1" || cost.Version != "v1" || len(cost.Turns) != 1 {
		t.Errorf("cost map: cost %v, requests %d, model %q, version %q, %d turns", cost.Totals.Cost, cost.Totals.Requests, cost.Model, cost.Version, len(cost.Turns))
	}

	times, err := timemap.ParseFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if times.Title != "fix it" {
		t.Errorf("time map: the title is %q", times.Title)
	}
	want := map[string]int64{"model_wait": 2000, "model_think": 2000, "model_args": 1000, "model_text": 2000}
	var all int64
	for name, ms := range times.Ms {
		all += ms
		if w, ok := want[name]; ok && ms != w {
			t.Errorf("time map: %s is %d ms, want %d", name, ms, w)
		}
	}
	if all != 10000 {
		t.Errorf("time map adds up to %d ms, want 10000: %v", all, times.Ms)
	}

	f, err := tracefile.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sum, err := axon.SummarizeTrace(f)
	if err != nil {
		t.Fatal(err)
	}
	if sum.TotalCost != 1.125 || sum.Tools["bash"].Count != 1 || sum.Tools["bash"].TotalDuration != 3*time.Second {
		t.Errorf("stats: %+v", sum)
	}
}

// A turn still going on, or one that was cut off, has no span of its own yet.
func TestATurnWithoutItsEndIsRead(t *testing.T) {
	spans := aTurn()
	run, err := costmap.Parse(write(t, spans[:len(spans)-1]))
	if err != nil {
		t.Fatal(err)
	}
	if len(run.Turns) != 1 || run.Totals.Cost != 1.125 || run.Totals.Requests != 2 {
		t.Errorf("%d turns, cost %v, %d requests", len(run.Turns), run.Totals.Cost, run.Totals.Requests)
	}
}

func TestFilesFromBeforeSpansAreReadAsTheyAre(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.jsonl")
	old := `{"time":"2026-01-01T10:00:00Z","kind":"run","run":{"model":"m"}}` + "\n" + strings.Repeat("x", 1<<17) + "\n"
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := tracefile.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if got, err := io.ReadAll(f); err != nil || string(got) != old {
		t.Errorf("changed: %d bytes of %d, %v", len(got), len(old), err)
	}
}
