package costmap

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The fixtures are hand-written traces in exactly the shape tracefile.Open gives,
// because the map's contract is with that on-disk shape, not with the
// tracefile struct: a format change must fail here before it fails anywhere.

func writeTrace(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "trace.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

const (
	runLine      = `{"time":"2026-12-06T20:29:14Z","kind":"run","run":{"version":"2.12.1","provider":"openrouter","model":"glm-5.2","cwd":"C:\\work"}}`
	turnStart1   = `{"time":"2026-12-06T20:29:20Z","kind":"turn_start","turn":1}`
	turnStart2   = `{"time":"2026-12-06T20:31:00Z","kind":"turn_start","turn":2}`
	turnEnd1     = `{"time":"2026-12-06T20:30:30Z","kind":"turn_end","turn":1}`
	turnEnd2     = `{"time":"2026-12-06T20:31:40Z","kind":"turn_end","turn":2}`
	apiCall1     = `{"time":"2026-12-06T20:29:21Z","kind":"api_call","turn":1}`
	apiCall2     = `{"time":"2026-12-06T20:29:40Z","kind":"api_call","turn":1}`
	wireMain1    = `{"time":"2026-12-06T20:29:26Z","kind":"wire_reply","wire":{"role":"main","call":1,"elapsed_ms":5000}}`
	wireExpl1    = `{"time":"2026-12-06T20:29:39Z","kind":"wire_reply","wire":{"role":"explorer","call":2,"elapsed_ms":1000}}`
	usageMain1   = `{"time":"2026-12-06T20:29:27Z","kind":"usage","turn":1,"usage":{"prompt_tokens":1000,"completion_tokens":100,"cost":0.01}}`
	usageExpl1   = `{"time":"2026-12-06T20:29:39Z","kind":"usage","turn":1,"usage":{"prompt_tokens":500,"completion_tokens":50,"cost":0.001}}`
	usageMain2   = `{"time":"2026-12-06T20:31:20Z","kind":"usage","turn":2,"usage":{"prompt_tokens":2000,"completion_tokens":200,"cost":0.02}}`
	tornLine     = `{"time":"2026-12-06T20:29:30Z","kind":"tool_call","turn":1,"tool":{"id":"t1","name":"read","args":{"pat`
	toolCallA1   = `{"time":"2026-12-06T20:29:28Z","kind":"tool_call","turn":1,"tool":{"id":"t1","name":"read","args":{"path":"C:\\proj\\big.go"}}}`
	toolResultA1 = `{"time":"2026-12-06T20:29:29Z","kind":"tool_result","turn":1,"tool":{"id":"t1","name":"read","result":"line1\nline2"}}`
	toolCallA2   = `{"time":"2026-12-06T20:29:31Z","kind":"tool_call","turn":1,"tool":{"id":"t2","name":"read","args":{"path":"C:\\proj\\big.go"}}}`
	toolResultA2 = `{"time":"2026-12-06T20:29:32Z","kind":"tool_result","turn":1,"tool":{"id":"t2","name":"read","result":"same file again, 10 bytes"}}`
	toolCallB1   = `{"time":"2026-12-06T20:29:33Z","kind":"tool_call","turn":1,"tool":{"id":"t3","name":"bash","args":{"command":"go test ./internal/..."}}}`
	toolResultB1 = `{"time":"2026-12-06T20:29:34Z","kind":"tool_result","turn":1,"tool":{"id":"t3","name":"bash","result":"ok"}}`
	toolCallB2   = `{"time":"2026-12-06T20:29:35Z","kind":"tool_call","turn":1,"tool":{"id":"t4","name":"bash","args":{"command":"go test ./..."}}}`
	toolResultB2 = `{"time":"2026-12-06T20:29:36Z","kind":"tool_result","turn":1,"tool":{"id":"t4","name":"bash","result":"ok too"}}`
)

func parse(t *testing.T, path string) *Run {
	t.Helper()
	run, err := Parse(path)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func turnByNumber(t *testing.T, run *Run, n int) *Turn {
	t.Helper()
	for i := range run.Turns {
		if run.Turns[i].Turn == n {
			return &run.Turns[i]
		}
	}
	t.Fatalf("no turn %d in %+v", n, run.Turns)
	return nil
}

// Costs, tokens and request counts land on the turn the usage line names, and
// side-model usage is counted separately from main requests.
func TestUsageLandsOnItsTurn(t *testing.T) {
	run := parse(t, writeTrace(t, runLine, turnStart1, apiCall1, wireMain1, usageMain1, wireExpl1, usageExpl1, turnEnd1))

	tr := turnByNumber(t, run, 1)
	if tr.Cost != 0.011 {
		t.Fatalf("turn cost = %v, want 0.011 (main + explorer)", tr.Cost)
	}
	if tr.PromptTokens != 1500 || tr.CompletionTokens != 150 {
		t.Fatalf("tokens = %d↑ %d↓, want 1500↑ 150↓", tr.PromptTokens, tr.CompletionTokens)
	}
	if run.Totals.Requests != 1 {
		t.Fatalf("main requests = %d, want 1 (explorer does not count)", run.Totals.Requests)
	}
	if len(tr.Calls) != 2 {
		t.Fatalf("calls = %d, want 2 (one main, one explorer)", len(tr.Calls))
	}
	if tr.Calls[0].Role != "main" || tr.Calls[1].Role != "explorer" {
		t.Fatalf("roles = %q, %q, want main, explorer", tr.Calls[0].Role, tr.Calls[1].Role)
	}
	if tr.Calls[0].ElapsedMS != 5000 {
		t.Fatalf("main elapsed = %d, want 5000 from wire_reply", tr.Calls[0].ElapsedMS)
	}
}

// Two reads of the same file are one cause, and the family of go-test runs is
// another; bytes, not call count, decide which cause is the big one.
func TestCausesClusterByFileAndCommandFamily(t *testing.T) {
	run := parse(t, writeTrace(t, runLine, turnStart1, apiCall1,
		toolCallA1, toolResultA1, // read big.go (16 bytes)
		toolCallA2, toolResultA2, // read big.go again (25 bytes)
		toolCallB1, toolResultB1, // go test ./internal/...
		toolCallB2, toolResultB2, // go test ./...
		wireMain1, usageMain1, turnEnd1))

	tr := turnByNumber(t, run, 1)
	if len(tr.Causes) != 2 {
		t.Fatalf("causes = %d (%+v), want 2 clusters", len(tr.Causes), tr.Causes)
	}
	first := tr.Causes[0]
	if first.Kind != "tool_result" || first.Tool != "read" {
		t.Fatalf("top cause = %s/%s, want tool_result/read", first.Kind, first.Tool)
	}
	if first.Count != 2 {
		t.Fatalf("top cause count = %d, want 2 reads merged", first.Count)
	}
	if first.Bytes != 11+25 {
		t.Fatalf("top cause bytes = %d, want %d", first.Bytes, 11+25)
	}
	second := tr.Causes[1]
	if second.Key != "sh go test" {
		t.Fatalf("second cause key = %q, want \"sh go test\"", second.Key)
	}
}

// The bytes a turn's tools produced belong to the next call's prompt: that is
// why one call costs more than the one before it, and it must show up as
// new_bytes on that call.
func TestNewBytesAttachesToTheFollowingCall(t *testing.T) {
	run := parse(t, writeTrace(t, runLine, turnStart1, apiCall1,
		wireMain1, usageMain1, // call 1, nothing new
		apiCall2, // second call: the reads above are its new prompt content
		toolCallA1, toolResultA1,
		wireMain1, usageMain1, turnEnd1))

	tr := turnByNumber(t, run, 1)
	if len(tr.Calls) != 2 {
		t.Fatalf("calls = %d, want 2", len(tr.Calls))
	}
	if tr.Calls[0].NewBytes != 0 {
		t.Fatalf("call 1 new_bytes = %d, want 0", tr.Calls[0].NewBytes)
	}
	if tr.Calls[1].NewBytes != len("line1\nline2") {
		t.Fatalf("call 2 new_bytes = %d, want the read's 11 bytes", tr.Calls[1].NewBytes)
	}
}

// Tool wall time comes from the gap between call and result, summed per turn.
func TestToolTimeComesFromCallToResult(t *testing.T) {
	run := parse(t, writeTrace(t, runLine, turnStart1, apiCall1,
		toolCallA1, toolResultA1, // 1s
		wireMain1, usageMain1, turnEnd1))

	tr := turnByNumber(t, run, 1)
	if tr.ToolMS != 1000 {
		t.Fatalf("tool_ms = %d, want 1000", tr.ToolMS)
	}
	if tr.ModelMS != 5000 {
		t.Fatalf("model_ms = %d, want 5000", tr.ModelMS)
	}
	if tr.SpanMS != 70000 { // 20:29:20 -> 20:30:30
		t.Fatalf("span_ms = %d, want 70000", tr.SpanMS)
	}
}

// A turn with cost at least three times the median is flagged: that flag is
// the click target.
func TestHeavyTurnIsFlaggedAgainstTheMedian(t *testing.T) {
	three := []string{runLine}
	for i, cost := range []float64{0.001, 0.001, 0.001, 0.03} {
		turn := i + 1
		three = append(three,
			mk(`{"time":"2026-12-06T20:%02d:00Z","kind":"turn_start","turn":%d}`, turn, turn),
			mk(`{"time":"2026-12-06T20:%02d:01Z","kind":"usage","turn":%d,"usage":{"prompt_tokens":10,"completion_tokens":1,"cost":%v}}`, turn, turn, cost),
			mk(`{"time":"2026-12-06T20:%02d:02Z","kind":"turn_end","turn":%d}`, turn, turn))
	}
	run := parse(t, writeTrace(t, three...))

	if got := run.Heaviest; len(got) != 1 || got[0] != 4 {
		t.Fatalf("heaviest = %v, want [4]", got)
	}
	if !turnByNumber(t, run, 4).Heavy {
		t.Fatal("turn 4 is not marked heavy")
	}
	if turnByNumber(t, run, 1).Heavy {
		t.Fatal("turn 1 wrongly marked heavy")
	}
}

// A torn line — the trace was cut mid-write — is skipped and the rest of the
// trace still parses.
func TestTornLineDoesNotCostTheTrace(t *testing.T) {
	run := parse(t, writeTrace(t, runLine, tornLine, toolCallA1, toolResultA1, wireMain1, usageMain1, turnEnd1))
	if run.Totals.Cost != 0.01 {
		t.Fatalf("cost = %v, want 0.01 from the healthy lines", run.Totals.Cost)
	}
}

// The run header comes from the run line; the version/model read by the
// front page must not be empty when the trace carries it.
func TestRunHeaderComesFromTheRunLine(t *testing.T) {
	run := parse(t, writeTrace(t, runLine, turnStart1, usageMain1, turnEnd1))
	if run.Model != "glm-5.2" || run.Provider != "openrouter" || run.Version != "2.12.1" {
		t.Fatalf("header = %s/%s/%s, want openrouter/glm-5.2/2.12.1", run.Provider, run.Model, run.Version)
	}
	if run.Totals.Cost != 0.01 {
		t.Fatalf("totals cost = %v, want 0.01", run.Totals.Cost)
	}
}

// A trace that ends mid-turn (no turn_end) still shows the turn, ending at
// its last usage line.
func TestTurnWithoutEndStillRenders(t *testing.T) {
	run := parse(t, writeTrace(t, runLine, turnStart1, apiCall1, wireMain1, usageMain1))
	tr := turnByNumber(t, run, 1)
	if tr.End.IsZero() {
		t.Fatal("turn has no end after falling back to the last call")
	}
}

// JSON round-trips: the extension consumes Parse output as JSON, so exported
// fields must marshal and the unexported scratch must not leak.
func TestRunMarshalsCleanJSON(t *testing.T) {
	run := parse(t, writeTrace(t, runLine, turnStart1, apiCall1, toolCallA1, toolResultA1, wireMain1, usageMain1, turnEnd1))
	b, err := json.Marshal(run)
	if err != nil {
		t.Fatal(err)
	}
	var back Run
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if len(back.Turns) != len(run.Turns) {
		t.Fatalf("round trip lost turns: %d -> %d", len(run.Turns), len(back.Turns))
	}
	if strings.Contains(string(b), "toolAccum") {
		t.Fatal("unexported scratch leaked into JSON")
	}
}

// DefaultPath picks the newest .jsonl under the cache dir, or nothing — the
// extension calls it when it has no trace path of its own.
func TestDefaultPathFindsTheNewestTrace(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LocalAppData", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CACHE_HOME", dir)

	base, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(base, "axon", "trace")
	if err := os.MkdirAll(cache, 0o755); err != nil {
		t.Fatal(err)
	}
	oldTrace := filepath.Join(cache, "20261206-010101-1.jsonl")
	newTrace := filepath.Join(cache, "20261206-020202-2.jsonl")
	for _, p := range []string{oldTrace, newTrace} {
		if err := os.WriteFile(p, []byte("{}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		// ModTime resolution is coarse; force the order.
		os.Chtimes(newTrace, time.Now(), time.Now().Add(time.Second))
	}
	if got := DefaultPath(); got != newTrace {
		t.Fatalf("DefaultPath() = %q, want %q", got, newTrace)
	}
}

func mk(format string, args ...any) string {
	return fmt.Sprintf(format, args...)
}
