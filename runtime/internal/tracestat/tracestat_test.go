package tracestat

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// statLine builds one JSONL trace line in the exact shape tracefile.Open gives.
func statLine(t time.Time, kind string, body string) string {
	return `{"time":"` + t.UTC().Format(time.RFC3339Nano) + `","kind":"` + kind + `"` + body + "}\n"
}

func statTool(t time.Time, kind, id, name string, extra string) string {
	return statLine(t, kind, `,"tool":{"id":"`+id+`","name":"`+name+`"`+extra+`}`)
}

func fixedTime(sec int) time.Time {
	return time.Date(2025, 1, 1, 10, 0, sec, 0, time.UTC)
}

func summarize(t *testing.T, lines ...string) *TraceSummary {
	t.Helper()
	s, err := SummarizeTrace(strings.NewReader(strings.Join(lines, "")))
	if err != nil {
		t.Fatalf("SummarizeTrace: %v", err)
	}
	return s
}

func TestSummarizeTraceToolPairing(t *testing.T) {
	start := fixedTime(0)
	s := summarize(t,
		statTool(start, "tool_call", "call-1", "read", ``),
		statTool(start.Add(100*time.Millisecond), "tool_result", "call-1", "read", ``),
		statTool(start, "tool_call", "call-2", "bash", ``),
		statTool(start.Add(300*time.Millisecond), "tool_result", "call-2", "bash", ``),
		// Same tool name again: the second call must not be merged into the
		// first's duration by adjacency — the id does the pairing.
		statTool(start, "tool_call", "call-3", "read", ``),
		statTool(start.Add(50*time.Millisecond), "tool_result", "call-3", "read", ``),
	)
	if got := s.Tools["read"]; got.Count != 2 || got.TotalDuration != 150*time.Millisecond {
		t.Fatalf("read stat: count=%d total=%v, want 2 and 150ms", got.Count, got.TotalDuration)
	}
	if got := s.Tools["bash"]; got.Count != 1 || got.AvgDuration != 300*time.Millisecond {
		t.Fatalf("bash stat: count=%d avg=%v, want 1 and 300ms", got.Count, got.AvgDuration)
	}
}

func TestSummarizeTraceConcurrentPairingByID(t *testing.T) {
	// Two calls of the same tool overlapping: pairing must be by id, not by
	// adjacency or name.
	start := fixedTime(0)
	s := summarize(t,
		statTool(start, "tool_call", "a", "bash", ``),
		statTool(start, "tool_call", "b", "bash", ``),
		statTool(start.Add(100*time.Millisecond), "tool_result", "a", "bash", ``),
		statTool(start.Add(500*time.Millisecond), "tool_result", "b", "bash", ``),
	)
	if got := s.Tools["bash"]; got.Count != 2 || got.TotalDuration != 600*time.Millisecond {
		t.Fatalf("bash stat: count=%d total=%v, want 2 and 600ms", got.Count, got.TotalDuration)
	}
}

func TestSummarizeTraceTokensAndCost(t *testing.T) {
	start := fixedTime(0)
	usage := func(pt, ct, cached int, cost float64) string {
		return statLine(start, "usage", `,"usage":{"prompt_tokens":`+itoa(pt)+`,"completion_tokens":`+itoa(ct)+`,"cached_tokens":`+itoa(cached)+`,"cost":`+costJSON(cost)+`}`)
	}
	s := summarize(t,
		statLine(start, "api_call", ``),
		usage(100, 50, 40, 0.0100),
		statLine(start.Add(time.Second), "api_call", ``),
		usage(200, 80, 60, 0.0250),
	)
	if s.APICalls != 2 {
		t.Fatalf("APICalls = %d, want 2", s.APICalls)
	}
	if s.PromptTokens != 300 || s.CompletionTokens != 130 || s.CachedTokens != 100 {
		t.Fatalf("tokens = %d/%d/%d, want 300/130/100", s.PromptTokens, s.CompletionTokens, s.CachedTokens)
	}
	if diff := s.TotalCost - 0.0350; diff > 1e-9 || diff < -1e-9 {
		t.Fatalf("TotalCost = %v, want 0.0350", s.TotalCost)
	}
	if s.WallTime != time.Second {
		t.Fatalf("WallTime = %v, want 1s", s.WallTime)
	}
}

func TestSummarizeTraceErrors(t *testing.T) {
	start := fixedTime(0)
	s := summarize(t,
		statTool(start, "tool_call", "e1", "bash", ``),
		statTool(start.Add(10*time.Millisecond), "tool_error", "e1", "bash", ``),
		statLine(start.Add(20*time.Millisecond), "error", `,"text":"boom"`),
		statTool(start, "tool_call", "e2", "read", ``),
		statTool(start.Add(5*time.Millisecond), "tool_result", "e2", "read", ``),
	)
	if s.ErrorCount != 2 {
		t.Fatalf("ErrorCount = %d, want 2", s.ErrorCount)
	}
	if got := s.Tools["bash"]; got.Errors != 1 || got.Count != 1 {
		t.Fatalf("bash errors = %d/%d, want 1/1", got.Errors, got.Count)
	}
	if got := s.Tools["read"]; got.Errors != 0 {
		t.Fatalf("read errors = %d, want 0", got.Errors)
	}
}

func TestSummarizeTraceUnfinishedCalls(t *testing.T) {
	// A call opened and never closed counts as a call — counted at open —
	// but contributes no duration and no error.
	start := fixedTime(0)
	s := summarize(t,
		statTool(start, "tool_call", "u1", "write", ``),
		statLine(start.Add(time.Second), "turn_end", ``),
	)
	if got := s.Tools["write"]; got.Count != 1 || got.TotalDuration != 0 || got.Timed != 0 {
		t.Fatalf("write stat: %+v, want count=1 timed=0 total=0", got)
	}
	if s.ErrorCount != 0 {
		t.Fatalf("ErrorCount = %d, want 0 (no close event arrived)", s.ErrorCount)
	}
	if len(s.Slowest) != 0 {
		t.Fatalf("Slowest = %+v, want empty (untimed calls never rank)", s.Slowest)
	}
}

func TestSummarizeTraceAvgOverTimedOnly(t *testing.T) {
	// Two timed calls (100ms, 300ms) plus one unfinished: the average is
	// over the two timed calls, 200ms, not 400/3.
	start := fixedTime(0)
	s := summarize(t,
		statTool(start, "tool_call", "a", "bash", ``),
		statTool(start.Add(100*time.Millisecond), "tool_result", "a", "bash", ``),
		statTool(start, "tool_call", "b", "bash", ``),
		statTool(start.Add(300*time.Millisecond), "tool_result", "b", "bash", ``),
		statTool(start, "tool_call", "c", "bash", ``),
	)
	got := s.Tools["bash"]
	if got.Count != 3 || got.Timed != 2 || got.AvgDuration != 200*time.Millisecond {
		t.Fatalf("bash stat: %+v, want count=3 timed=2 avg=200ms", got)
	}
}

func TestSummarizeTracePhantomClose(t *testing.T) {
	// A close event with no matching open (duplicate close, or a call line
	// lost to a torn log) adds nothing: no count, no duration, no ranking.
	start := fixedTime(0)
	s := summarize(t,
		statTool(start.Add(500*time.Millisecond), "tool_result", "ghost", "bash", ``),
		statTool(start, "tool_call", "real", "read", ``),
		statTool(start.Add(100*time.Millisecond), "tool_result", "real", "read", ``),
		statTool(start.Add(200*time.Millisecond), "tool_result", "real", "read", ``),
	)
	if got := s.Tools["bash"]; got.Count != 0 {
		t.Fatalf("bash stat: %+v, want no phantom count", got)
	}
	if got := s.Tools["read"]; got.Count != 1 || got.TotalDuration != 100*time.Millisecond {
		t.Fatalf("read stat: %+v, want count=1 total=100ms (duplicate close ignored)", got)
	}
	if len(s.Slowest) != 1 || s.Slowest[0].Tool != "read" {
		t.Fatalf("Slowest = %+v, want only the real call", s.Slowest)
	}
}

func TestSummarizeTraceErrorWithoutToolPayload(t *testing.T) {
	// A tool_error that lost its tool object is still a failure.
	start := fixedTime(0)
	s := summarize(t, statLine(start, "tool_error", ``))
	if s.ErrorCount != 1 {
		t.Fatalf("ErrorCount = %d, want 1", s.ErrorCount)
	}
}

func TestSummarizeTraceKindNullNotAnEvent(t *testing.T) {
	if _, err := SummarizeTrace(strings.NewReader(`{"kind":null}` + "\n" + `{"kind":"api_call"}` + "\n" + `{"kind":null}` + "\n")); err != nil {
		t.Fatalf("real api_call should carry the summary: %v", err)
	}
	if _, err := SummarizeTrace(strings.NewReader(`{"kind":null}` + "\n")); err == nil {
		t.Fatal("kind:null alone is zero valid events: want error")
	}
}

func TestSummarizeTraceSlowestRanking(t *testing.T) {
	start := fixedTime(0)
	lines := []string{}
	for i, ms := range []int{10, 500, 200, 3000, 1000} {
		id := "s" + itoa(i)
		name := "tool" + itoa(i)
		lines = append(lines,
			statTool(start, "tool_call", id, name, ``),
			statTool(start.Add(time.Duration(ms)*time.Millisecond), "tool_result", id, name, ``))
	}
	// A slow failed call: 2000ms, must land second.
	lines = append(lines,
		statTool(start, "tool_call", "sx", "toolx", ``),
		statTool(start.Add(2000*time.Millisecond), "tool_error", "sx", "toolx", ``))
	s := summarize(t, lines...)

	want := []struct {
		tool string
		d    time.Duration
		err  bool
	}{{"tool3", 3000 * time.Millisecond, false}, {"toolx", 2000 * time.Millisecond, true}, {"tool4", 1000 * time.Millisecond, false}}
	if len(s.Slowest) != 3 {
		t.Fatalf("Slowest has %d entries, want 3", len(s.Slowest))
	}
	for i, w := range want {
		got := s.Slowest[i]
		if got.Tool != w.tool || got.Duration != w.d || got.Error != w.err {
			t.Fatalf("Slowest[%d] = %+v, want %s %v err=%v", i, got, w.tool, w.d, w.err)
		}
	}
}

func TestSummarizeTraceSlowestFewerThanThree(t *testing.T) {
	start := fixedTime(0)
	s := summarize(t,
		statTool(start, "tool_call", "a", "read", ``),
		statTool(start.Add(time.Second), "tool_result", "a", "read", ``),
	)
	if len(s.Slowest) != 1 || s.Slowest[0].Tool != "read" {
		t.Fatalf("Slowest = %+v, want one read call", s.Slowest)
	}
}

func TestSummarizeTraceIdentity(t *testing.T) {
	start := fixedTime(0)
	s := summarize(t,
		statLine(start, "run", `,"run":{"version":"dev","provider":"openrouter","model":"x/y","cwd":"/tmp/work"}`),
		statLine(start.Add(10*time.Millisecond), "session_start", `,"session":{"id":"sess-1","cwd":"/tmp/work","provider":"openrouter","model":"x/y"}`),
		statLine(start.Add(time.Second), "session_end", `,"session":{"id":"sess-1"}`),
	)
	if s.SessionID != "sess-1" || s.Model != "x/y" || s.CWD != "/tmp/work" {
		t.Fatalf("identity = %q/%q/%q, want sess-1/x/y//tmp/work", s.SessionID, s.Model, s.CWD)
	}
}

func TestSummarizeTraceMalformedLines(t *testing.T) {
	start := fixedTime(0)
	s := summarize(t,
		"",
		"   \n",
		"{not json at all\n",
		`{"time":"nope","kind":"usage","usage":{"prompt_tokens":1}}`+"\n", // bad timestamp, still decodes
		statLine(start, "api_call", ``),
		statLine(start.Add(time.Second), "usage", `,"usage":{"prompt_tokens":10,"completion_tokens":5}`),
		`{"kind":"tool_call","tool":`+"\n", // torn line
		statLine(start.Add(2*time.Second), "turn_end", ``),
	)
	if s.APICalls != 1 || s.PromptTokens != 10 || s.CompletionTokens != 5 {
		t.Fatalf("totals = %d/%d/%d, want 1/10/5", s.APICalls, s.PromptTokens, s.CompletionTokens)
	}
	if s.WallTime != 2*time.Second {
		t.Fatalf("WallTime = %v, want 2s", s.WallTime)
	}
}

func TestSummarizeTraceZeroValidEvents(t *testing.T) {
	for _, in := range rangeCases() {
		if _, err := SummarizeTrace(strings.NewReader(in)); err == nil {
			t.Fatalf("SummarizeTrace(%q) succeeded, want error on zero valid events", in)
		}
	}
}

func rangeCases() []string {
	return []string{"", "\n\n", "garbage\n{bad\n", `{"no_kind_field":true}` + "\n"}
}

func TestSummarizeTraceEmptyAndMalformedOnly(t *testing.T) {
	// A line with no "kind" field is not a trace event.
	if _, err := SummarizeTrace(strings.NewReader(`{"hello":"world"}` + "\n")); err == nil {
		t.Fatal("want error for trace without any kind field")
	}
}

func TestSummarizeTraceOrphanError(t *testing.T) {
	// A tool_error whose call line was lost (or that carries no id) is still
	// a failure — the richer line counts for at least as much as the bare one.
	start := fixedTime(0)
	s := summarize(t,
		statLine(start, "tool_error", `,"tool":{"name":"bash"}`),
		statLine(start, "tool_error", ``),
	)
	if s.ErrorCount != 2 {
		t.Fatalf("ErrorCount = %d, want 2", s.ErrorCount)
	}
	// And a duplicate close must not count twice.
	s = summarize(t,
		statTool(start, "tool_call", "d1", "bash", ``),
		statTool(start.Add(10*time.Millisecond), "tool_error", "d1", "bash", ``),
		statTool(start.Add(20*time.Millisecond), "tool_error", "d1", "bash", ``),
	)
	if s.ErrorCount != 1 {
		t.Fatalf("ErrorCount = %d, want 1 (duplicate close)", s.ErrorCount)
	}
	if got := s.Tools["bash"]; got.Count != 1 || got.Errors != 1 {
		t.Fatalf("bash stat: %+v, want count=1 errors=1", got)
	}
}

func TestSummarizeTraceDuplicateOpen(t *testing.T) {
	// A repeated open for one id is a torn log, not two calls — before or
	// after the call has closed.
	start := fixedTime(0)
	s := summarize(t,
		statTool(start, "tool_call", "x", "read", ``),
		statTool(start, "tool_call", "x", "read", ``),
		statTool(start.Add(100*time.Millisecond), "tool_result", "x", "read", ``),
		statTool(start.Add(200*time.Millisecond), "tool_call", "x", "read", ``),
		statTool(start.Add(300*time.Millisecond), "tool_result", "x", "read", ``),
	)
	if got := s.Tools["read"]; got.Count != 1 || got.Timed != 1 {
		t.Fatalf("read stat: %+v, want count=1 timed=1 (replayed pair ignored)", got)
	}
}

func TestSummarizeTraceUsageWithoutAPICall(t *testing.T) {
	// Providers that report usage without a separate api_call event still
	// deserve an honest call count.
	start := fixedTime(0)
	s := summarize(t,
		statLine(start, "usage", `,"usage":{"prompt_tokens":10,"completion_tokens":5}`),
		statLine(start.Add(time.Second), "usage", `,"usage":{"prompt_tokens":10,"completion_tokens":5}`),
	)
	if s.APICalls != 2 {
		t.Fatalf("APICalls = %d, want 2", s.APICalls)
	}
}

func TestSummarizeTraceAPICallBeatsUsageFallback(t *testing.T) {
	start := fixedTime(0)
	s := summarize(t,
		statLine(start, "api_call", ``),
		statLine(start, "usage", `,"usage":{"prompt_tokens":10,"completion_tokens":5}`),
		statLine(start.Add(time.Second), "usage", `,"usage":{"prompt_tokens":10,"completion_tokens":5}`),
	)
	if s.APICalls != 1 {
		t.Fatalf("APICalls = %d, want 1 (api_call events are the count)", s.APICalls)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	digits := ""
	for n > 0 {
		digits = string(rune('0'+n%10)) + digits
		n /= 10
	}
	return digits
}

func costJSON(f float64) string {
	// Small fixed-precision costs only, per the literals in these tests.
	s := strconv.FormatFloat(f, 'f', -1, 64)
	return s
}
