package costmap

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCostmapRealTraceOrderingAndNilSafety(t *testing.T) {
	// Real trace order: tool_result -> api_call -> wire_reply -> usage.
	// Also includes malformed nil-payload run/usage lines and an unclosed turn.
	lines := []string{
		`{"t":"2026-12-09T10:00:00Z","kind":"run"}`,
		`{"t":"2026-12-09T10:00:00Z","kind":"run","run":{"version":"1","provider":"or","model":"m","cwd":"."}}`,
		`{"t":"2026-12-09T10:00:01Z","turn":1,"kind":"turn_start"}`,
		`{"t":"2026-12-09T10:00:01Z","turn":1,"kind":"api_call"}`,
		`{"t":"2026-12-09T10:00:02Z","turn":1,"kind":"wire_reply","wire":{"role":"main","elapsed_ms":1000}}`,
		`{"t":"2026-12-09T10:00:02Z","turn":1,"kind":"usage"}`, // nil usage must not panic
		`{"t":"2026-12-09T10:00:02Z","turn":1,"kind":"usage","usage":{"prompt_tokens":100,"completion_tokens":20,"cost":0.01}}`,
		`{"t":"2026-12-09T10:00:03Z","turn":1,"kind":"tool_call","tool":{"id":"t1","name":"read_file","args":{"path":"a.go"}}}`,
		`{"t":"2026-12-09T10:00:04Z","turn":1,"kind":"tool_result","tool":{"id":"t1","name":"read_file","result":"hello world"}}`,
		`{"t":"2026-12-09T10:00:05Z","turn":1,"kind":"api_call"}`,
		`{"t":"2026-12-09T10:00:06Z","turn":1,"kind":"wire_reply","wire":{"role":"main","elapsed_ms":1200}}`,
		`{"t":"2026-12-09T10:00:06Z","turn":1,"kind":"usage","usage":{"prompt_tokens":200,"completion_tokens":30,"cost":0.02}}`,
		// Second usage without wire_reply must NOT double-count 1200ms
		`{"t":"2026-12-09T10:00:07Z","turn":1,"kind":"usage","usage":{"prompt_tokens":50,"completion_tokens":10,"cost":0.005}}`,
		`{"t":"2026-12-09T10:00:08Z","turn":1,"kind":"turn_end"}`,
		// Unclosed turn with no calls -> End is zero; SpanMS must not be negative
		`{"t":"2026-12-09T10:00:09Z","turn":2,"kind":"turn_start"}`,
	}

	p := filepath.Join(t.TempDir(), "trace.jsonl")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	run, err := Parse(p)
	if err != nil {
		t.Fatalf("ParseFile: %v", err)
	}
	if len(run.Turns) != 2 {
		t.Fatalf("turns = %d, want 2", len(run.Turns))
	}
	t1 := run.Turns[0]
	if t1.Requests != 3 {
		t.Fatalf("turn 1 Requests = %d, want 3 (not double-counted)", t1.Requests)
	}
	if len(t1.Calls) != 3 {
		t.Fatalf("turn 1 Calls = %d, want 3", len(t1.Calls))
	}
	if t1.Calls[1].NewBytes != len("hello world") {
		t.Fatalf("call 2 NewBytes = %d, want %d (api_call must not wipe pending)", t1.Calls[1].NewBytes, len("hello world"))
	}
	if t1.Calls[2].ElapsedMS != 0 {
		t.Fatalf("call 3 without wire_reply had ElapsedMS = %d, want 0", t1.Calls[2].ElapsedMS)
	}
	if run.Totals.SpanMS < 0 {
		t.Fatalf("Totals.SpanMS = %d, must not be negative when last turn has zero End", run.Totals.SpanMS)
	}
}
