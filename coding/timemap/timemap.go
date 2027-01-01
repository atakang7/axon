// Package timemap answers "where did the time and tokens of my runs go" from
// the traces agents already keep. Every millisecond of a turn is
// given to exactly one high-level category (model waiting, reasoning, a tool
// family, compaction, harness), so a run's categories add up to its active
// time. Time outside turns (the user reading, idle gaps) is not counted.
package timemap

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/tracefile"
)

// Category is one row of the heatmap.
type Category struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Group string `json:"group"`
}

// Categories in display order.
var Categories = []Category{
	{"model_wait", "Waiting for first token", "Model"},
	{"model_think", "Reasoning", "Model"},
	{"model_text", "Writing answer text", "Model"},
	{"model_args", "Writing tool arguments", "Model"},
	{"model_retry", "Failed / retried calls", "Model"},
	{"tool_read", "Read & search", "Tools"},
	{"tool_edit", "Edit files", "Tools"},
	{"tool_shell", "Shell, build & test", "Tools"},
	{"tool_browser", "Browser & screenshots", "Tools"},
	{"tool_judge", "Council / brother (web LLMs)", "Tools"},
	{"tool_plan", "Planning & memory", "Tools"},
	{"tool_other", "Other tools", "Tools"},
	{"context", "Context compaction", "Harness"},
	{"harness", "Harness between steps", "Harness"},
}

// IdleGap is the longest gap counted while nothing is in flight. Anything
// longer is the user away, not the agent working.
const IdleGap = 10 * time.Minute

// TopSpans is how many of the longest spans a run keeps per category.
const TopSpans = 8

// Span is one interval worth investigating: a tool call, or a model call's
// share of one category.
type Span struct {
	Ms    int64  `json:"ms"`
	Turn  int    `json:"turn"`
	At    string `json:"at"`
	Label string `json:"label"`
}

// Tokens are the usage reported by the provider over a run.
type Tokens struct {
	Calls      int     `json:"calls"`
	Prompt     int     `json:"prompt"`
	Cached     int     `json:"cached"`
	Completion int     `json:"completion"`
	Cost       float64 `json:"cost"`
	MaxPrompt  int     `json:"max_prompt"`
	Failed     int     `json:"failed"`
}

// Run is one trace file: one process, one or more turns.
type Run struct {
	File   string            `json:"file"`
	Start  time.Time         `json:"start"`
	Cwd    string            `json:"cwd"`
	Model  string            `json:"model"`
	Title  string            `json:"title"`
	Turns  int               `json:"turns"`
	Active int64             `json:"active_ms"`
	Ms     map[string]int64  `json:"ms"`
	Count  map[string]int    `json:"count"`
	Tok    Tokens            `json:"tok"`
	Top    map[string][]Span `json:"top"`
	Notes  map[string]int    `json:"notes,omitempty"`
}

type openTool struct {
	cat, label string
	start      time.Time
	order      int
}

type parser struct {
	run *Run

	inTurn bool
	turn   int
	last   time.Time

	tools    map[string]*openTool
	toolSeq  int
	model    bool
	mStart   time.Time
	streamed bool
	stream   string
	callMs   map[string]int64
	callN    int

	titleNext bool
}

// ParseFile parses one trace file.
func ParseFile(path string) (*Run, error) {
	f, err := tracefile.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r, err := Parse(f)
	if err != nil {
		return nil, err
	}
	r.File = filepath.Base(path)
	return r, nil
}

// maxLine is how much of a line is kept. Longer lines (wire requests, big
// writes) are cut; only their head is ever needed.
const maxLine = 1 << 20

// Parse reads one trace stream.
func Parse(rd io.Reader) (*Run, error) {
	p := &parser{
		run: &Run{
			Ms: map[string]int64{}, Count: map[string]int{},
			Top: map[string][]Span{}, Notes: map[string]int{},
		},
		tools:  map[string]*openTool{},
		callMs: map[string]int64{},
	}
	br := bufio.NewReaderSize(rd, maxLine)
	var head []byte
	for {
		line, err := br.ReadSlice('\n')
		truncated := false
		if err == bufio.ErrBufferFull {
			head = append(head[:0], line...)
			truncated = true
			for err == bufio.ErrBufferFull {
				_, err = br.ReadSlice('\n')
			}
			line = head
		}
		if len(bytes.TrimSpace(line)) > 0 {
			p.line(line, truncated)
		}
		if err == io.EOF {
			break
		}
		if err != nil && err != bufio.ErrBufferFull {
			return nil, err
		}
	}
	p.finish()
	return p.run, nil
}

var (
	kindStream = [][]byte{[]byte(`"kind":"reasoning"`), []byte(`"kind":"token"`), []byte(`"kind":"tool_arg_delta"`)}
	kindWire   = []byte(`"kind":"wire_`)
)

type event struct {
	Time time.Time       `json:"time"`
	Kind string          `json:"kind"`
	Turn json.RawMessage `json:"turn"`
	Text string          `json:"text"`
	Err  string          `json:"err"`
	Run  *struct {
		Model string `json:"model"`
		Cwd   string `json:"cwd"`
	} `json:"run"`
	Session *struct {
		Cwd   string `json:"cwd"`
		Model string `json:"model"`
	} `json:"session"`
	Tool *struct {
		ID   string          `json:"id"`
		Name string          `json:"name"`
		Args json.RawMessage `json:"args"`
	} `json:"tool"`
	Usage *struct {
		PromptTokens     int     `json:"prompt_tokens"`
		CompletionTokens int     `json:"completion_tokens"`
		CachedTokens     int     `json:"cached_tokens"`
		Cost             float64 `json:"cost"`
	} `json:"usage"`
	Wire *struct {
		Reply *struct {
			Content string `json:"content"`
		} `json:"reply"`
	} `json:"wire"`
}

// fastTime reads the leading "time" field without a full JSON decode; the
// streaming deltas are most of a trace's lines.
func fastTime(line []byte) (time.Time, bool) {
	const pre = `{"time":"`
	if !bytes.HasPrefix(line, []byte(pre)) {
		return time.Time{}, false
	}
	rest := line[len(pre):]
	i := bytes.IndexByte(rest, '"')
	if i < 0 {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, string(rest[:i]))
	return t, err == nil
}

func (p *parser) line(line []byte, truncated bool) {
	for i, k := range kindStream {
		if bytes.Contains(line[:min(len(line), 120)], k) {
			t, ok := fastTime(line)
			if !ok {
				return
			}
			p.advance(t, "")
			if p.model {
				p.streamed = true
				p.stream = [...]string{"reasoning", "token", "tool_arg_delta"}[i]
			}
			return
		}
	}
	if bytes.Contains(line[:min(len(line), 120)], kindWire) {
		t, ok := fastTime(line)
		if !ok {
			return
		}
		p.advance(t, "")
		head := line[:min(len(line), 4096)]
		if bytes.Contains(head, []byte(`"wire_request"`)) && bytes.Contains(head, []byte("You name coding sessions")) {
			p.titleNext = true
		} else if p.titleNext && bytes.Contains(head, []byte(`"wire_reply"`)) {
			p.titleNext = false
			var e event
			if !truncated && json.Unmarshal(line, &e) == nil && e.Wire != nil && e.Wire.Reply != nil {
				if p.run.Title == "" {
					p.run.Title = oneLine(e.Wire.Reply.Content, 100)
				}
			}
		}
		return
	}
	var e event
	if err := json.Unmarshal(line, &e); err != nil {
		if !truncated {
			return
		}
		// A cut tool_call: recover what the drill-down needs.
		t, ok := fastTime(line)
		if !ok {
			return
		}
		e.Time = t
		e.Kind = between(line, `"kind":"`, `"`)
		if e.Kind != "tool_call" {
			return
		}
		e.Tool = &struct {
			ID   string          `json:"id"`
			Name string          `json:"name"`
			Args json.RawMessage `json:"args"`
		}{ID: between(line, `"id":"`, `"`), Name: between(line, `"name":"`, `"`)}
	}
	p.event(&e)
}

func between(b []byte, a, z string) string {
	i := bytes.Index(b, []byte(a))
	if i < 0 {
		return ""
	}
	rest := b[i+len(a):]
	j := bytes.Index(rest, []byte(z))
	if j < 0 {
		return ""
	}
	return string(rest[:j])
}

func turnOf(raw json.RawMessage) int {
	s := strings.Trim(string(raw), `"`)
	n, _ := strconv.Atoi(s)
	return n
}

func (p *parser) event(e *event) {
	r := p.run
	switch e.Kind {
	case "run":
		if e.Run != nil {
			r.Model, r.Cwd = e.Run.Model, e.Run.Cwd
		}
	case "session_start":
		if e.Session != nil {
			if r.Cwd == "" {
				r.Cwd = e.Session.Cwd
			}
			if r.Model == "" {
				r.Model = e.Session.Model
			}
		}
	}
	if r.Start.IsZero() && !e.Time.IsZero() {
		r.Start = e.Time
	}

	switch e.Kind {
	case "turn_start", "user_input":
		if !p.inTurn {
			p.inTurn = true
			p.last = e.Time
			r.Turns++
		} else {
			p.advance(e.Time, e.Kind)
		}
		if t := turnOf(e.Turn); t > 0 {
			p.turn = t
		}
		if e.Kind == "user_input" && r.Title == "" {
			r.Title = userTitle(e.Text)
		}
		return
	}

	p.advance(e.Time, e.Kind)

	switch e.Kind {
	case "turn_end":
		p.closeAll(e.Time)
		p.inTurn = false
	case "api_call":
		if p.model {
			// The previous call never reported usage: failed, cut or retried.
			p.failCall(e.Time)
		}
		p.model, p.mStart, p.streamed, p.stream = true, e.Time, false, ""
		p.callN++
	case "usage":
		if e.Usage != nil {
			u := e.Usage
			r.Tok.Calls++
			r.Tok.Prompt += u.PromptTokens
			r.Tok.Cached += u.CachedTokens
			r.Tok.Completion += u.CompletionTokens
			r.Tok.Cost += u.Cost
			if u.PromptTokens > r.Tok.MaxPrompt {
				r.Tok.MaxPrompt = u.PromptTokens
			}
			p.endCall(e.Time, callLabel(p.callN, u.PromptTokens, u.CachedTokens, u.CompletionTokens))
		}
	case "assistant_end":
		if p.model {
			p.endCall(e.Time, "call "+strconv.Itoa(p.callN)+" (no usage)")
		}
	case "tool_call":
		if p.model {
			p.endCall(e.Time, "call "+strconv.Itoa(p.callN)+" (no usage)")
		}
		if e.Tool != nil {
			p.toolSeq++
			p.tools[e.Tool.ID] = &openTool{
				cat: ToolCategory(e.Tool.Name), label: ToolLabel(e.Tool.Name, e.Tool.Args),
				start: e.Time, order: p.toolSeq,
			}
			r.Count[ToolCategory(e.Tool.Name)]++
		}
	case "tool_result", "tool_error":
		if e.Tool != nil {
			if t, ok := p.tools[e.Tool.ID]; ok {
				label := t.label
				if e.Kind == "tool_error" {
					label += "  [error: " + oneLine(e.Err, 60) + "]"
				}
				p.addSpan(t.cat, Span{Ms: ms(e.Time.Sub(t.start)), Turn: p.turn, At: t.start.Format("15:04:05"), Label: label})
				delete(p.tools, e.Tool.ID)
			}
		}
	case "prune_end":
		r.Count["context"]++
	case "info":
		if strings.Contains(e.Text, "without acting; nudging") {
			r.Notes["reasoning nudges"]++
		} else if strings.Contains(e.Text, "clearing old tool re") {
			r.Notes["input budget clears"]++
		}
	case "error":
		r.Notes["errors"]++
	}
}

// advance gives the time since the last event to whatever was in flight.
func (p *parser) advance(t time.Time, kind string) {
	if !p.inTurn || t.IsZero() {
		return
	}
	if p.last.IsZero() || t.Before(p.last) {
		p.last = t
		return
	}
	gap := t.Sub(p.last)
	p.last = t
	cat := ""
	switch {
	case len(p.tools) > 0:
		cat = p.oldestTool().cat
	case p.model && !p.streamed:
		cat = "model_wait"
	case p.model:
		switch p.stream {
		case "reasoning":
			cat = "model_think"
		case "tool_arg_delta":
			cat = "model_args"
		default:
			cat = "model_text"
		}
	case kind == "prune_end":
		cat = "context"
	default:
		if gap > IdleGap {
			return
		}
		cat = "harness"
	}
	// Nothing at all for this long while something was in flight: the machine
	// slept or the call hung. Count the cap, flag the stall.
	if gap > IdleGap {
		gap = IdleGap
		p.run.Notes["stalls over 10m"]++
	}
	d := ms(gap)
	p.run.Ms[cat] += d
	p.run.Active += d
	if p.model && len(p.tools) == 0 {
		p.callMs[cat] += d
	}
	if cat == "context" {
		p.addSpan("context", Span{Ms: d, Turn: p.turn, At: p.last.Add(-gap).Format("15:04:05"), Label: "compaction"})
	}
}

func (p *parser) oldestTool() *openTool {
	var best *openTool
	for _, t := range p.tools {
		if best == nil || t.order < best.order {
			best = t
		}
	}
	return best
}

func (p *parser) endCall(t time.Time, label string) {
	for cat, d := range p.callMs {
		if d > 0 {
			p.addSpan(cat, Span{Ms: d, Turn: p.turn, At: p.mStart.Format("15:04:05"), Label: label})
		}
	}
	p.callMs = map[string]int64{}
	p.model = false
}

func (p *parser) failCall(t time.Time) {
	var total int64
	for cat, d := range p.callMs {
		p.run.Ms[cat] -= d
		total += d
	}
	p.run.Ms["model_retry"] += total
	p.run.Tok.Failed++
	p.callMs = map[string]int64{}
	if total > 0 {
		p.addSpan("model_retry", Span{Ms: total, Turn: p.turn, At: p.mStart.Format("15:04:05"),
			Label: "call " + strconv.Itoa(p.callN) + " never reported usage"})
	}
	p.model = false
}

func (p *parser) closeAll(t time.Time) {
	for id, tl := range p.tools {
		p.addSpan(tl.cat, Span{Ms: ms(t.Sub(tl.start)), Turn: p.turn, At: tl.start.Format("15:04:05"), Label: tl.label + "  [no result]"})
		delete(p.tools, id)
	}
	if p.model {
		p.failCall(t)
	}
}

func (p *parser) finish() {
	p.closeAll(p.last)
	for k, v := range p.run.Ms {
		if v <= 0 {
			delete(p.run.Ms, k)
		}
	}
}

func (p *parser) addSpan(cat string, s Span) {
	if s.Ms <= 0 {
		return
	}
	top := append(p.run.Top[cat], s)
	sort.Slice(top, func(i, j int) bool { return top[i].Ms > top[j].Ms })
	if len(top) > TopSpans {
		top = top[:TopSpans]
	}
	p.run.Top[cat] = top
}

func ms(d time.Duration) int64 { return d.Milliseconds() }

func callLabel(n, prompt, cached, out int) string {
	s := "call " + strconv.Itoa(n) + ": " + kTok(prompt) + " in"
	if cached > 0 {
		s += " (" + kTok(cached) + " cached)"
	}
	return s + ", " + kTok(out) + " out"
}

func kTok(n int) string {
	if n >= 1000 {
		return strconv.FormatFloat(float64(n)/1000, 'f', 1, 64) + "k"
	}
	return strconv.Itoa(n)
}

// ToolCategory maps a tool name to its heatmap row.
func ToolCategory(name string) string {
	n := strings.ToLower(name)
	if i := strings.LastIndex(n, "__"); i >= 0 {
		n = n[i+2:]
	}
	switch n {
	case "read", "read_file", "grep", "glob", "search", "outline", "explore", "scout", "view_image", "list_dir", "ls", "find", "tool_search", "web_search", "web_fetch", "fetch":
		return "tool_read"
	case "write", "write_file", "edit", "multi_edit", "apply_patch", "git_checkpoint":
		return "tool_edit"
	case "bash", "bash_output", "kill_shell", "shell", "exec", "run", "powershell":
		return "tool_shell"
	case "council", "brother", "mentor", "judge":
		return "tool_judge"
	case "todo_write", "task", "goal", "plan", "memory_search", "memory", "remember":
		return "tool_plan"
	}
	for _, s := range []string{"screenshot", "page", "click", "fill", "navigate", "snapshot", "evaluate_script", "press_key", "console", "hover", "browser", "drag", "upload"} {
		if strings.Contains(n, s) {
			return "tool_browser"
		}
	}
	if strings.HasPrefix(n, "memory") {
		return "tool_plan"
	}
	return "tool_other"
}

// ToolLabel is a short human description of one call.
func ToolLabel(name string, args json.RawMessage) string {
	var a map[string]any
	if len(args) > 0 {
		_ = json.Unmarshal(args, &a)
	}
	str := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := a[k].(string); ok && strings.TrimSpace(v) != "" {
				return v
			}
		}
		return ""
	}
	if v := str("command", "cmd"); v != "" {
		return name + ": " + oneLine(v, 110)
	}
	if v := str("path", "file_path", "file"); v != "" {
		return name + " " + shortPath(v)
	}
	if v := str("pattern", "query", "url", "prompt", "question", "title"); v != "" {
		return name + ": " + oneLine(v, 100)
	}
	return name
}

func shortPath(p string) string {
	p = filepath.ToSlash(p)
	parts := strings.Split(p, "/")
	if len(parts) > 3 {
		parts = parts[len(parts)-3:]
	}
	return strings.Join(parts, "/")
}

func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// userTitle turns the first user message into a title, skipping the memory
// block axon prepends.
func userTitle(text string) string {
	if i := strings.LastIndex(text, "</AXON_MEMORY>"); i >= 0 {
		text = text[i+len("</AXON_MEMORY>"):]
	}
	return oneLine(text, 100)
}
