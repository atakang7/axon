package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	axon "github.com/atakang7/axon/v2/runtime"
)

// writeTrace writes a JSONL trace file the way ui.TraceLog does, in dir, and
// returns its path.
func writeTrace(t *testing.T, dir, name string, lines ...string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(strings.Join(lines, "")), 0o600); err != nil {
		t.Fatalf("write trace: %v", err)
	}
	return path
}

func statLineAt(t time.Time, kind string, body string) string {
	return `{"time":"` + t.UTC().Format(time.RFC3339Nano) + `","kind":"` + kind + `"` + body + "}\n"
}

func sampleTraceLines(start time.Time) []string {
	return []string{
		statLineAt(start, "run", `,"run":{"version":"dev","provider":"openrouter","model":"z/z","cwd":"/work"}`),
		statLineAt(start, "session_start", `,"session":{"id":"sess-9","cwd":"/work","model":"z/z"}`),
		statLineAt(start, "api_call", ``),
		statLineAt(start.Add(200*time.Millisecond), "tool_call", `,"tool":{"id":"t1","name":"read"}`),
		statLineAt(start.Add(500*time.Millisecond), "tool_result", `,"tool":{"id":"t1","name":"read"}`),
		statLineAt(start.Add(600*time.Millisecond), "tool_call", `,"tool":{"id":"t2","name":"bash"}`),
		statLineAt(start.Add(1200*time.Millisecond), "tool_error", `,"tool":{"id":"t2","name":"bash"}`),
		statLineAt(start.Add(1500*time.Millisecond), "usage", `,"usage":{"prompt_tokens":100,"completion_tokens":50,"cost":0.0123}`),
		statLineAt(start.Add(2*time.Second), "turn_end", ``),
	}
}

func TestStatsHumanOutput(t *testing.T) {
	start := time.Now().Add(-time.Minute)
	path := writeTrace(t, t.TempDir(), "trace.jsonl", sampleTraceLines(start)...)

	summary, err := axon.SummarizeTraceFile(path)
	if err != nil {
		t.Fatalf("SummarizeTraceFile: %v", err)
	}
	out := renderStats(summary, path)
	for _, want := range []string{
		"trace: trace.jsonl",
		"session: sess-9",
		"model: z/z",
		"cwd: /work",
		"wall time: 2.0s",
		"api calls: 1",
		"errors: 1",
		"100 prompt, 50 completion",
		"cost: $0.0123",
		"tools (by total duration):",
		"bash",
		"read",
		"slowest calls:",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("human output missing %q:\n%s", want, out)
		}
	}

	// Tools table sorted by total duration descending: bash (600ms) before
	// read (300ms).
	bashIdx := strings.Index(out, " bash")
	readIdx := strings.Index(out, " read")
	if bashIdx == -1 || readIdx == -1 || bashIdx > readIdx {
		t.Fatalf("tools not sorted by total duration desc:\n%s", out)
	}
	// Slowest ranking: bash (600ms) first.
	if !strings.Contains(out[strings.Index(out, "slowest calls:"):], "bash") {
		t.Fatalf("slowest calls should lead with bash:\n%s", out)
	}
}

func TestStatsJSONOutput(t *testing.T) {
	start := time.Now().Add(-time.Minute)
	path := writeTrace(t, t.TempDir(), "trace.jsonl", sampleTraceLines(start)...)

	summary, err := axon.SummarizeTraceFile(path)
	if err != nil {
		t.Fatalf("SummarizeTraceFile: %v", err)
	}
	var buf strings.Builder
	if err := json.NewEncoder(&buf).Encode(summary); err != nil {
		t.Fatalf("encode: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(buf.String()), &decoded); err != nil {
		t.Fatalf("decoded JSON: %v", err)
	}
	if decoded["session_id"] != "sess-9" || decoded["model"] != "z/z" || decoded["cwd"] != "/work" {
		t.Fatalf("JSON identity wrong: %v", decoded)
	}
	if decoded["api_calls"] != float64(1) || decoded["error_count"] != float64(1) {
		t.Fatalf("JSON counts wrong: %v", decoded)
	}
	if decoded["total_cost"] != 0.0123 {
		t.Fatalf("JSON cost wrong: %v", decoded)
	}
	tools, ok := decoded["tools"].(map[string]any)
	if !ok || len(tools) != 2 {
		t.Fatalf("JSON tools wrong: %v", decoded["tools"])
	}
	if slowest, ok := decoded["slowest"].([]any); !ok || len(slowest) != 2 {
		t.Fatalf("JSON slowest wrong: %v", decoded["slowest"])
	}
}

func TestStatsNewestFileSelection(t *testing.T) {
	dir := t.TempDir()
	start := time.Now().Add(-time.Hour)

	// Three files; the middle one by name is the newest by modtime.
	old := writeTrace(t, dir, "20250101-000001-1.jsonl", sampleTraceLines(start)...)
	if err := os.Chtimes(old, start, start); err != nil {
		t.Fatal(err)
	}
	future := start.Add(2 * time.Hour)
	// The newest file's trace carries a distinct cost, so the assertion
	// proves the summary came from the newest file, not merely that the
	// file matched.
	newest := writeTrace(t, dir, "20250102-000001-2.jsonl",
		statLineAt(start.Add(time.Minute), "api_call", ``),
		statLineAt(start.Add(time.Minute+time.Second), "usage", `,"usage":{"prompt_tokens":7,"completion_tokens":3,"cost":0.05}`))
	if err := os.Chtimes(newest, future, future); err != nil {
		t.Fatal(err)
	}
	mid := writeTrace(t, dir, "20250103-000001-3.jsonl", sampleTraceLines(start)...)
	if err := os.Chtimes(mid, start.Add(time.Minute), start.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}

	got := newestJSONL(dir)
	if got != newest {
		t.Fatalf("newestJSONL = %q, want %q", got, newest)
	}

	summary, err := axon.SummarizeTraceFile(got)
	if err != nil {
		t.Fatalf("SummarizeTraceFile: %v", err)
	}
	if summary.TotalCost != 0.05 {
		t.Fatalf("TotalCost = %v, want 0.05 from the newest trace", summary.TotalCost)
	}
}

func TestStatsNoTraceFound(t *testing.T) {
	// An empty dir yields "" from newestJSONL, which statsCmd turns into a
	// clear error (exit path covered by main's os.Exit(1)).
	if got := newestJSONL(t.TempDir()); got != "" {
		t.Fatalf("newestJSONL on empty dir = %q, want empty", got)
	}
	_, err := axon.SummarizeTraceFile(filepath.Join(t.TempDir(), "missing.jsonl"))
	if err == nil {
		t.Fatal("SummarizeTraceFile on missing file: want error")
	}
}

func TestStatsUnreadableTraceFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.jsonl")
	if err := os.WriteFile(path, []byte("this is not json at all\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := axon.SummarizeTraceFile(path)
	if err == nil || !strings.Contains(err.Error(), "no valid trace events") {
		t.Fatalf("want zero-valid-events error, got %v", err)
	}
}
