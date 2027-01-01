package timemap

import (
	"strings"
	"testing"
)

const sample = `{"time":"2026-12-08T18:00:00Z","kind":"run","run":{"model":"m1","cwd":"/p/axon"}}
{"time":"2026-12-08T18:00:01Z","kind":"turn_start","turn":1}
{"time":"2026-12-08T18:00:01Z","kind":"user_input","turn":1,"text":"<AXON_MEMORY>x</AXON_MEMORY>\nfix the bug"}
{"time":"2026-12-08T18:00:02Z","kind":"api_call","turn":1}
{"time":"2026-12-08T18:00:07Z","kind":"reasoning","turn":1,"text":"a"}
{"time":"2026-12-08T18:00:10Z","kind":"tool_arg_delta","turn":1,"tool":{"name":"bash","args_delta":"{"}}
{"time":"2026-12-08T18:00:12Z","kind":"usage","turn":1,"usage":{"prompt_tokens":1000,"cached_tokens":800,"completion_tokens":50,"cost":0.01}}
{"time":"2026-12-08T18:00:12Z","kind":"tool_call","turn":1,"tool":{"id":"t1","name":"bash","args":{"command":"go test ./..."}}}
{"time":"2026-12-08T18:00:42Z","kind":"tool_result","turn":1,"tool":{"id":"t1","name":"bash","result":"ok"}}
{"time":"2026-12-08T18:00:43Z","kind":"api_call","turn":1}
{"time":"2026-12-08T18:00:53Z","kind":"api_call","turn":1}
{"time":"2026-12-08T18:00:55Z","kind":"token","turn":1,"text":"done"}
{"time":"2026-12-08T18:00:57Z","kind":"usage","turn":1,"usage":{"prompt_tokens":1100,"completion_tokens":10}}
{"time":"2026-12-08T18:00:57Z","kind":"assistant_end","turn":1,"text":"done"}
{"time":"2026-12-08T18:00:58Z","kind":"turn_end","turn":1}
{"time":"2026-12-08T19:00:00Z","kind":"user_input","turn":2,"text":"next"}
{"time":"2026-12-08T19:00:01Z","kind":"turn_end","turn":2}
`

func TestParseAttributesEverySecondOnce(t *testing.T) {
	r, err := Parse(strings.NewReader(sample))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int64{
		"harness":     1000 + 1000 + 1000 + 1000, // gaps with nothing in flight
		"model_wait":  5000 + 2000,               // to first stream, for each successful call
		"model_think": 3000,
		"model_args":  2000,
		"model_text":  2000,
		"tool_shell":  30000,
		"model_retry": 10000, // call that never reported usage
	}
	for k, v := range want {
		if r.Ms[k] != v {
			t.Errorf("%s = %d, want %d (all: %v)", k, r.Ms[k], v, r.Ms)
		}
	}
	var sum int64
	for _, v := range r.Ms {
		sum += v
	}
	if sum != r.Active {
		t.Errorf("categories sum %d != active %d", sum, r.Active)
	}
	if r.Turns != 2 || r.Title != "fix the bug" || r.Model != "m1" {
		t.Errorf("turns=%d title=%q model=%q", r.Turns, r.Title, r.Model)
	}
	if r.Tok.Calls != 2 || r.Tok.Prompt != 2100 || r.Tok.Cached != 800 || r.Tok.Failed != 1 {
		t.Errorf("tokens %+v", r.Tok)
	}
	if top := r.Top["tool_shell"]; len(top) != 1 || top[0].Label != "bash: go test ./..." {
		t.Errorf("shell spans %+v", top)
	}
}

func TestToolCategory(t *testing.T) {
	cases := map[string]string{
		"read_file": "tool_read", "edit": "tool_edit", "bash": "tool_shell",
		"council": "tool_judge", "take_screenshot": "tool_browser",
		"mcp__chrome__navigate_page": "tool_browser", "todo_write": "tool_plan", "weird": "tool_other",
	}
	for in, want := range cases {
		if got := ToolCategory(in); got != want {
			t.Errorf("%s -> %s, want %s", in, got, want)
		}
	}
}

func TestLongLineIsCutNotFatal(t *testing.T) {
	big := `{"time":"2026-12-08T18:00:03Z","kind":"tool_call","turn":1,"tool":{"id":"t9","name":"write_file","args":{"path":"a.go","content":"` +
		strings.Repeat("x", maxLine+10) + `"}}}` + "\n"
	in := `{"time":"2026-12-08T18:00:01Z","kind":"user_input","turn":1,"text":"go"}` + "\n" + big +
		`{"time":"2026-12-08T18:00:13Z","kind":"tool_result","turn":1,"tool":{"id":"t9","name":"write_file"}}` + "\n"
	r, err := Parse(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if r.Ms["tool_edit"] != 10000 {
		t.Errorf("tool_edit = %d, all %v", r.Ms["tool_edit"], r.Ms)
	}
}

func TestStallIsCapped(t *testing.T) {
	in := `{"time":"2026-12-08T18:00:00Z","kind":"user_input","turn":1,"text":"go"}
{"time":"2026-12-08T18:00:00Z","kind":"api_call","turn":1}
{"time":"2026-12-08T21:00:00Z","kind":"api_call","turn":1}
{"time":"2026-12-08T21:00:01Z","kind":"usage","turn":1,"usage":{"prompt_tokens":1,"completion_tokens":1}}
`
	r, err := Parse(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Ms["model_retry"]; got != IdleGap.Milliseconds() {
		t.Errorf("retry = %d, want capped %d", got, IdleGap.Milliseconds())
	}
	if r.Notes["stalls over 10m"] != 1 {
		t.Errorf("notes %v", r.Notes)
	}
}
