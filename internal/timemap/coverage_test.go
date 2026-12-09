package timemap

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

var t0 = time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)

func at(sec int) string { return t0.Add(time.Duration(sec) * time.Second).Format(time.RFC3339Nano) }

func ev(sec int, rest string) string { return `{"time":"` + at(sec) + `",` + rest + `}` }

func TestDefaultDirAndLoadErrors(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Setenv("LocalAppData", "")
	} else if runtime.GOOS != "darwin" {
		t.Setenv("XDG_CACHE_HOME", "")
		t.Setenv("HOME", "")
	}
	if runtime.GOOS != "darwin" && DefaultDir() != "" {
		t.Errorf("DefaultDir without a cache dir = %q", DefaultDir())
	}
	if _, err := LoadDir(filepath.Join(t.TempDir(), "missing"), time.Time{}, ""); err == nil {
		t.Error("missing dir must fail")
	}
}

func TestLoadDirSkipsUnparseableFiles(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"good.jsonl", "bad.jsonl"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(ev(0, `"kind":"turn_start","turn":1`)+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	old := parseFile
	parseFile = func(p string) (*Run, error) {
		if strings.HasSuffix(p, "bad.jsonl") {
			return nil, errors.New("bad")
		}
		return old(p)
	}
	defer func() { parseFile = old }()
	runs, err := LoadDir(dir, time.Time{}, "")
	if err != nil || len(runs) != 1 || runs[0].File != "good.jsonl" {
		t.Fatalf("runs = %v, %v", runs, err)
	}
}

func TestParseFileErrors(t *testing.T) {
	if _, err := ParseFile(filepath.Join(t.TempDir(), "none")); err == nil {
		t.Error("missing file must fail")
	}
	if _, err := ParseFile(t.TempDir()); err == nil {
		t.Error("a directory cannot be parsed")
	}
	if _, err := Parse(iotest.ErrReader(errors.New("boom"))); err == nil {
		t.Error("reader error must surface")
	}
}

func TestFastTimeAndBetween(t *testing.T) {
	if _, ok := fastTime([]byte(`{"time":"unterminated`)); ok {
		t.Error("unterminated time")
	}
	if _, ok := fastTime([]byte(`{"time":"bad","kind":"x"}`)); ok {
		t.Error("bad time")
	}
	if between([]byte(`abc`), "x", "y") != "" || between([]byte(`ax`), "a", "y") != "" {
		t.Error("between")
	}
}

func TestParseCoversEveryEventPath(t *testing.T) {
	big := strings.Repeat("x", maxLine+10)
	lines := []string{
		`{"kind":"token"}`,      // stream line with no time
		`{"kind":"wire_reply"}`, // wire line with no time
		ev(0, `"kind":"run","run":{"model":"m","cwd":"c"}`),
		ev(0, `"kind":"session_start","session":{"cwd":"other","model":"other"}`),
		ev(0, `"kind":"user_input","turn":"1","text":"<AXON_MEMORY>x</AXON_MEMORY> fix the bug"`),
		ev(1, `"kind":"turn_start","turn":1`),
		ev(1, `"kind":"wire_request","body":"You name coding sessions"`),
		ev(2, `"kind":"wire_reply","wire":{"reply":{"content":"ignored, user title wins"}}`),
		ev(2, `"kind":"api_call"`),
		ev(3, `"kind":"api_call"`), // previous call never reported usage
		ev(4, `"kind":"reasoning"`),
		ev(5, `"kind":"tool_arg_delta"`),
		ev(6, `"kind":"token"`),
		ev(7, `"kind":"usage","usage":{"prompt_tokens":1500,"cached_tokens":1000,"completion_tokens":5}`),
		ev(7, `"kind":"api_call"`),
		ev(8, `"kind":"token"`),
		ev(9, `"kind":"assistant_end"`),
		ev(9, `"kind":"api_call"`),
		ev(10, `"kind":"tool_call","tool":{"id":"a","name":"bash","args":{"command":"go test"}}`),
		ev(11, `"kind":"tool_call","tool":{"id":"b","name":"read","args":{"path":"/a/b/c/d.go"}}`),
		ev(12, `"kind":"tool_error","err":"boom","tool":{"id":"a"}`),
		ev(13, `"kind":"tool_result","tool":{"id":"b"}`),
		ev(13, `"kind":"tool_result","tool":{"id":"unknown"}`),
		ev(5, `"kind":"info","text":"clock went backwards"`),
		ev(14, `"kind":"prune_end"`),
		ev(15, `"kind":"info","text":"model replied without acting; nudging"`),
		ev(15, `"kind":"info","text":"clearing old tool results"`),
		ev(15, `"kind":"error"`),
		ev(15, `"kind":"tool_call","tool":{"id":"c","name":"page_click"}`),
		ev(15, `"kind":"api_call"`),
		ev(15+int((11*time.Minute)/time.Second), `"kind":"token"`), // stall while a tool is open
		ev(2000, `"kind":"turn_end","turn":1`),
		ev(2000+int((11*time.Minute)/time.Second), `"kind":"turn_start","turn":2`), // idle between turns
		ev(2700, `"kind":"user_input","turn":2`),
		// Truncated lines.
		ev(2701, `"kind":"tool_call","tool":{"id":"t","name":"grep","args":{"pattern":"`+big+`"}}`),
		ev(2702, `"kind":"other","x":"`+big+`"`),
		`{"kind":"tool_call","x":"` + big + `"}`,
		ev(2703, `"kind":"tool_result","tool":{"id":"t"}`),
		ev(2703, `"kind":"wire_request","x":"You name coding sessions"`),
		ev(2704, `"kind":"wire_reply","x":"`+big+`"`),
	}
	r, err := Parse(strings.NewReader(strings.Join(lines, "\n")))
	if err != nil {
		t.Fatal(err)
	}
	if r.Model != "m" || r.Cwd != "c" || r.Title != "fix the bug" || r.Turns != 2 {
		t.Errorf("header = %q %q %q %d", r.Model, r.Cwd, r.Title, r.Turns)
	}
	if r.Tok.Failed < 2 || r.Tok.Calls != 1 || r.Tok.MaxPrompt != 1500 {
		t.Errorf("tok = %+v", r.Tok)
	}
	for _, k := range []string{"reasoning nudges", "input budget clears", "errors", "stalls over 10m"} {
		if r.Notes[k] == 0 {
			t.Errorf("note %q missing: %v", k, r.Notes)
		}
	}
	if r.Count["tool_shell"] != 1 || r.Count["tool_read"] != 2 || r.Count["tool_browser"] != 1 || r.Count["context"] != 1 {
		t.Errorf("count = %v", r.Count)
	}
	if len(r.Top["tool_shell"]) == 0 || !strings.Contains(r.Top["tool_shell"][0].Label, "[error: boom]") {
		t.Errorf("shell spans = %+v", r.Top["tool_shell"])
	}
	if len(r.Top["tool_browser"]) == 0 || !strings.Contains(r.Top["tool_browser"][0].Label, "[no result]") {
		t.Errorf("browser spans = %+v", r.Top["tool_browser"])
	}
	if len(r.Top["tool_read"]) < 2 {
		t.Errorf("truncated grep call must still close: %+v", r.Top["tool_read"])
	}
	for _, k := range []string{"model_think", "model_args", "model_text", "model_retry", "context"} {
		if r.Ms[k] <= 0 {
			t.Errorf("ms[%s] = %d (%v)", k, r.Ms[k], r.Ms)
		}
	}
}

func TestTitleFromNamingCall(t *testing.T) {
	r, err := Parse(strings.NewReader(strings.Join([]string{
		ev(0, `"kind":"turn_start","turn":1`),
		ev(1, `"kind":"wire_request","x":"You name coding sessions"`),
		ev(2, `"kind":"wire_reply","wire":{"reply":{"content":"  Fix   login  "}}`),
		ev(3, `"kind":"wire_reply","wire":{"reply":{"content":"later"}}`),
	}, "\n")))
	if err != nil || r.Title != "Fix login" {
		t.Fatalf("title = %q, %v", r.Title, err)
	}
}

func TestSpanListIsCapped(t *testing.T) {
	p := &parser{run: &Run{Top: map[string][]Span{}}}
	for i := 1; i <= TopSpans+3; i++ {
		p.addSpan("x", Span{Ms: int64(i)})
	}
	p.addSpan("x", Span{Ms: 0})
	if got := p.run.Top["x"]; len(got) != TopSpans || got[0].Ms != TopSpans+3 {
		t.Errorf("top = %+v", got)
	}
}

func TestLabelsAndCategories(t *testing.T) {
	if callLabel(2, 999, 0, 1200) != "call 2: 999 in, 1.2k out" {
		t.Errorf("callLabel = %q", callLabel(2, 999, 0, 1200))
	}
	cats := map[string]string{
		"mcp__x__Read": "tool_read", "edit": "tool_edit", "powershell": "tool_shell",
		"council": "tool_judge", "todo_write": "tool_plan", "browser_navigate": "tool_browser",
		"memory_store": "tool_plan", "weird": "tool_other",
	}
	for name, want := range cats {
		if got := ToolCategory(name); got != want {
			t.Errorf("ToolCategory(%s) = %s, want %s", name, got, want)
		}
	}
	labels := map[string]string{
		`{"cmd":"ls  -la"}`:            "t: ls -la",
		`{"file_path":"a/b/c/d/e.go"}`: "t c/d/e.go",
		`{"query":"  q "}`:             "t: q",
		`{"path":"   "}`:               "t",
		``:                             "t",
	}
	for args, want := range labels {
		if got := ToolLabel("t", []byte(args)); got != want {
			t.Errorf("ToolLabel(%s) = %q, want %q", args, got, want)
		}
	}
	if got := oneLine(strings.Repeat("é", 5), 3); got != "ééé…" {
		t.Errorf("oneLine = %q", got)
	}
}

func TestSessionStartFillsHeaderAndIdleGapIsDropped(t *testing.T) {
	if DefaultDir() == "" {
		t.Skip("no cache dir on this machine")
	}
	r, err := Parse(strings.NewReader(strings.Join([]string{
		`{"kind": not json`,
		ev(0, `"kind":"session_start","session":{"cwd":"c","model":"m"}`),
		ev(0, `"kind":"turn_start","turn":1`),
		ev(1, `"kind":"info"`),
		ev(1+int((11*time.Minute)/time.Second), `"kind":"info"`),
		ev(2+int((11*time.Minute)/time.Second), `"kind":"turn_end"`),
	}, "\n")))
	if err != nil {
		t.Fatal(err)
	}
	if r.Cwd != "c" || r.Model != "m" {
		t.Errorf("header = %q %q", r.Cwd, r.Model)
	}
	if r.Ms["harness"] != 2000 || r.Notes["stalls over 10m"] != 0 {
		t.Errorf("idle time must not count: ms=%v notes=%v", r.Ms, r.Notes)
	}
}
