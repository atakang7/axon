// Package costmap turns a saved Axon trace JSONL into a cost-and-time
// breakdown, so the question "where did the money and the minutes go" has a
// saved-data answer. It reads only what an agent's trace already holds: usage lines
// carry cost, wire_reply lines carry model latency and role, tool_call and
// tool_result lines carry the work that caused both.
//
// The unit of the map is the turn — how a session is mentally divided — and
// inside a turn the causes cluster by what was actually done (the same file
// read twice is one cause, fifteen go-test runs are one cause), not by tool
// call id. Cost lands on the API call that paid for it; time splits into
// model latency, tool execution and gaps between the two.
package costmap

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/tracefile"
)

// Run is one parsed trace: everything the run did, grouped by turn.
type Run struct {
	Trace     string    `json:"trace"`
	Version   string    `json:"version,omitempty"`
	Provider  string    `json:"provider,omitempty"`
	Model     string    `json:"model,omitempty"`
	Cwd       string    `json:"cwd,omitempty"`
	StartedAt time.Time `json:"started_at,omitempty"`
	Turns     []Turn    `json:"turns"`
	Totals    Totals    `json:"totals"`
	Heaviest  []int     `json:"heaviest,omitempty"`
	TopCauses []Cause   `json:"top_causes,omitempty"`
	TopTools  []Cluster `json:"top_tools,omitempty"`
}

// Totals sums the whole run. Cost comes from usage lines only — tool time is
// not billed, so it never enters cost.
type Totals struct {
	Cost             float64 `json:"cost"`
	PromptTokens     int     `json:"prompt_tokens"`
	CompletionTokens int     `json:"completion_tokens"`
	Requests         int     `json:"requests"`
	ModelMS          int64   `json:"model_ms"`
	ToolMS           int64   `json:"tool_ms"`
	SpanMS           int64   `json:"span_ms"`
}

// Turn is one agent turn: one user message and everything it triggered.
type Turn struct {
	Turn             int       `json:"turn"`
	Start            time.Time `json:"start"`
	End              time.Time `json:"end"`
	Cost             float64   `json:"cost"`
	PromptTokens     int       `json:"prompt_tokens"`
	CompletionTokens int       `json:"completion_tokens"`
	Requests         int       `json:"requests"`
	ModelMS          int64     `json:"model_ms"`
	ToolMS           int64     `json:"tool_ms"`
	SpanMS           int64     `json:"span_ms"`
	Heavy            bool      `json:"heavy,omitempty"`

	// toolAccum is parse-time scratch: the turn's tool results with their
	// wall time. Unexported so the exported JSON stays clean.
	toolAccum []rawCause

	Calls  []Call    `json:"calls,omitempty"`
	Causes []Cause   `json:"causes,omitempty"`
	Tools  []Cluster `json:"tools,omitempty"`
}

// Call is one model request inside a turn, the unit that gets billed.
type Call struct {
	N                int       `json:"n"`
	Role             string    `json:"role"`
	At               time.Time `json:"at"`
	ElapsedMS        int64     `json:"elapsed_ms,omitempty"`
	PromptTokens     int       `json:"prompt_tokens,omitempty"`
	CompletionTokens int       `json:"completion_tokens,omitempty"`
	Cost             float64   `json:"cost,omitempty"`
	// NewBytes is how much tool output was appended to the conversation
	// between the previous call and this one — the usual reason a call
	// costs more than the one before it.
	NewBytes int     `json:"new_bytes,omitempty"`
	Causes   []Cause `json:"causes,omitempty"`
}

// Cause is one clustered reason work happened: a file the agent kept reading,
// a command family it kept running. Bytes measure the output the cause fed
// into the conversation, which is what turns into cost on the next call.
type Cause struct {
	Kind    string `json:"kind"`
	Tool    string `json:"tool"`
	Key     string `json:"key"`
	Count   int    `json:"count"`
	Bytes   int    `json:"bytes"`
	Preview string `json:"preview,omitempty"`
}

// Cluster sums a family of tool calls: same key, aggregated time and output.
type Cluster struct {
	Key         string `json:"key"`
	Tool        string `json:"tool"`
	Count       int    `json:"count"`
	TotalMS     int64  `json:"total_ms"`
	ResultBytes int    `json:"result_bytes"`
}

// traceLine mirrors ui.traceLine in the shape the log actually writes. Only
// the fields the map needs are declared; json ignores the rest.
type traceLine struct {
	Time time.Time `json:"time"`
	Kind string    `json:"kind"`
	Turn int       `json:"turn"`
	Tool *struct {
		ID     string          `json:"id"`
		Name   string          `json:"name"`
		Args   json.RawMessage `json:"args"`
		Result string          `json:"result"`
	} `json:"tool"`
	Usage *struct {
		PromptTokens     int     `json:"prompt_tokens"`
		CompletionTokens int     `json:"completion_tokens"`
		Cost             float64 `json:"cost"`
	} `json:"usage"`
	Wire *struct {
		Role      string `json:"role"`
		Call      int    `json:"call"`
		ElapsedMS int64  `json:"elapsed_ms"`
		Err       string `json:"err"`
	} `json:"wire"`
	Run *struct {
		Version  string `json:"version"`
		Provider string `json:"provider"`
		Model    string `json:"model"`
		Cwd      string `json:"cwd"`
	} `json:"run"`
	Err string `json:"err"`
}

const apiCallKind = "api_call"

// Parse reads one trace file. A malformed row is skipped, not fatal: one
// torn line must not cost the whole session's answer.
func Parse(path string) (*Run, error) {
	f, err := tracefile.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	return read(path, f)
}

func read(name string, src io.Reader) (*Run, error) {
	r := &traceReader{run: &Run{Trace: name}, turns: map[int]*Turn{}, role: "main", opens: map[string]*traceLine{}}
	sc := bufio.NewScanner(src)
	sc.Buffer(make([]byte, 0, 64*1024), 64*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if !bytes.Contains(line, []byte(`"kind"`)) {
			continue
		}
		var t traceLine
		if err := json.Unmarshal(line, &t); err != nil {
			continue
		}
		r.event(&t)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	r.total()
	markHeavies(r.run)
	return r.run, nil
}

// traceReader folds trace events into a Run. Between events it holds the tool
// results seen since the last api_call (they are the new content of the next
// prompt), the role and elapsed of the last wire_reply (usage lines follow
// their reply), and each open tool call waiting for its result.
type traceReader struct {
	run       *Run
	turns     map[int]*Turn
	order     []int
	pending   []rawCause
	role      string
	elapsedMS int64
	opens     map[string]*traceLine
}

func (r *traceReader) turn(n int) *Turn { return get(r.turns, &r.order, n) }

func (r *traceReader) event(t *traceLine) {
	switch t.Kind {
	case "run":
		if t.Run != nil {
			r.run.Version, r.run.Provider, r.run.Model, r.run.Cwd = t.Run.Version, t.Run.Provider, t.Run.Model, t.Run.Cwd
			r.run.StartedAt = t.Time
		}
	case "turn_start":
		r.turn(t.Turn).Start = t.Time
	case "turn_end":
		r.turn(t.Turn).End = t.Time
	case apiCallKind:
		// Request counting and pending-cause attribution happen on "usage",
		// which follows api_call -> wire_reply in real traces.
		r.turn(t.Turn)
	case "tool_call":
		if t.Tool != nil {
			r.opens[t.Tool.ID] = t
		}
	case "tool_result", "tool_error":
		if t.Tool != nil {
			r.toolDone(t)
		}
	case "wire_reply":
		if t.Wire != nil {
			r.role = orDefault(t.Wire.Role, "main")
			r.elapsedMS = t.Wire.ElapsedMS
		}
	case "usage":
		if t.Usage != nil {
			r.usage(t)
		}
	}
}

func (r *traceReader) toolDone(t *traceLine) {
	tr := r.turn(t.Turn)
	bytes_ := len(t.Tool.Result)
	// Result came first, call second is not written; the call is
	// what carries the name on a match, else the result line itself.
	caller := r.opens[t.Tool.ID]
	toolName := t.Tool.Name
	var args json.RawMessage
	if caller != nil {
		toolName = caller.Tool.Name
		args = caller.Tool.Args
		delete(r.opens, t.Tool.ID)
	}
	tr.ToolMS += elapsedBetween(caller, t.Time)
	key := clusterKey(toolName, args)
	entry := rawCause{kind: t.Kind, tool: toolName, key: key, bytes: bytes_, result: t.Tool.Result, at: t.Time, ms: elapsedBetween(caller, t.Time)}
	r.pending = append(r.pending, entry)
	tr.toolAccum = append(tr.toolAccum, entry)
}

func (r *traceReader) usage(t *traceLine) {
	tr := r.turn(t.Turn)
	u := t.Usage
	c := Call{Role: r.role, At: t.Time, ElapsedMS: r.elapsedMS,
		PromptTokens: u.PromptTokens, CompletionTokens: u.CompletionTokens, Cost: u.Cost}
	c.NewBytes = sumBytes(r.pending)
	c.Causes = topCauses(r.pending, 3)
	tr.Cost += u.Cost
	tr.PromptTokens += u.PromptTokens
	tr.CompletionTokens += u.CompletionTokens
	tr.Requests++
	tr.ModelMS += r.elapsedMS
	tr.Calls = append(tr.Calls, c)
	// Role-specific side models (pruner, explorer) are their own
	// requests; the main agent's own request count is unchanged.
	if r.role == "main" {
		r.run.Totals.Requests++
	}
	r.run.Totals.Cost += u.Cost
	r.run.Totals.PromptTokens += u.PromptTokens
	r.run.Totals.CompletionTokens += u.CompletionTokens
	r.pending = r.pending[:0]
	r.elapsedMS = 0
}

// total closes the turns in the order they ran and sums the run.
func (r *traceReader) total() {
	run := r.run
	run.Turns = make([]Turn, 0, len(r.order))
	for _, n := range r.order {
		tr := r.turns[n]
		if tr.End.IsZero() && len(tr.Calls) > 0 {
			tr.End = tr.Calls[len(tr.Calls)-1].At
		}
		if !tr.Start.IsZero() && !tr.End.IsZero() {
			tr.SpanMS = tr.End.Sub(tr.Start).Milliseconds()
		}
		tr.Causes = topCauses(tr.toolAccum, 5)
		tr.Tools = clusters(tr.toolAccum)
		run.Turns = append(run.Turns, *tr)
		run.Totals.ModelMS += tr.ModelMS
		run.Totals.ToolMS += tr.ToolMS
	}
	if !run.StartedAt.IsZero() && len(run.Turns) > 0 {
		if lastEnd := run.Turns[len(run.Turns)-1].End; !lastEnd.IsZero() {
			run.Totals.SpanMS = lastEnd.Sub(run.StartedAt).Milliseconds()
		}
	}
}

func get(turns map[int]*Turn, order *[]int, n int) *Turn {
	t, ok := turns[n]
	if !ok {
		t = &Turn{Turn: n}
		turns[n] = t
		*order = append(*order, n)
	}
	return t
}

type rawCause struct {
	kind   string
	tool   string
	key    string
	bytes  int
	result string
	at     time.Time
	ms     int64
}

type timed = rawCause

func sumBytes(pending []rawCause) int {
	total := 0
	for _, c := range pending {
		total += c.bytes
	}
	return total
}

func elapsedBetween(caller *traceLine, resultAt time.Time) int64 {
	if caller == nil || caller.Time.IsZero() || resultAt.IsZero() || resultAt.Before(caller.Time) {
		return 0
	}
	return resultAt.Sub(caller.Time).Milliseconds()
}

// clusterKey names a cause the way a person would say it. The same file read
// three times must be one cause; the same command family must be one cause.
func clusterKey(tool string, args json.RawMessage) string {
	var a map[string]any
	if len(args) > 0 {
		_ = json.Unmarshal(args, &a)
	}
	switch tool {
	case "read", "write", "edit":
		if p, ok := strArg(a, "path", "file"); ok {
			return tool + " " + trimPath(p)
		}
	case "bash":
		if cmd, ok := strArg(a, "command", "cmd"); ok {
			return "sh " + commandFamily(cmd)
		}
	case "grep", "search":
		if q, ok := strArg(a, "pattern", "query"); ok {
			return tool + " /" + truncate(q, 40) + "/"
		}
	}
	for _, k := range []string{"path", "file", "url", "name", "query", "pattern"} {
		if v, ok := strArg(a, k); ok {
			return tool + " " + truncate(v, 48)
		}
	}
	return tool
}

// commandFamily reduces a shell command to its first meaningful words, so
// `go test ./... -run X` and `go test ./internal/...` land in one cluster.
func commandFamily(cmd string) string {
	fields := strings.Fields(cmd)
	if len(fields) == 0 {
		return "(empty)"
	}
	// Prefixes that make sense only with their verb: "go test", "git push".
	twoWord := map[string]bool{"go": true, "git": true, "npm": true, "pnpm": true, "cargo": true, "python": true, "pip": true}
	first := fields[0]
	if twoWord[first] && len(fields) > 1 {
		first += " " + fields[1]
	}
	return first
}

func trimPath(p string) string {
	p = strings.TrimSpace(p)
	if i := strings.LastIndexAny(p, `/\`); i >= 0 && i+1 < len(p) {
		dir, base := p[:i], p[i+1:]
		if len(dir) > 28 {
			dir = "…" + dir[len(dir)-27:]
		}
		return dir + "/" + base
	}
	return truncate(p, 48)
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

func strArg(args map[string]any, keys ...string) (string, bool) {
	for _, k := range keys {
		if v, ok := args[k]; ok {
			if s, ok := v.(string); ok && s != "" {
				return s, true
			}
		}
	}
	return "", false
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// topCauses ranks a pile of raw causes by bytes — bytes are what the next
// prompt is billed for — merging causes with the same key, and returns at
// most n of them.
func topCauses(raw []rawCause, n int) []Cause {
	byKey := map[string]*Cause{}
	var order []string
	for _, c := range raw {
		k := c.kind + "|" + c.key
		cause, ok := byKey[k]
		if !ok {
			cause = &Cause{Kind: c.kind, Tool: c.tool, Key: c.key}
			byKey[k] = cause
			order = append(order, k)
		}
		cause.Count++
		cause.Bytes += c.bytes
		if cause.Preview == "" && c.result != "" {
			cause.Preview = truncate(firstLine(c.result), 120)
		}
	}
	out := make([]Cause, 0, len(order))
	for _, k := range order {
		out = append(out, *byKey[k])
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Bytes > out[j].Bytes })
	if len(out) > n {
		out = out[:n]
	}
	return out
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return s
}

// clusters aggregates tool causes by key with their wall time, for the
// per-turn tool table.
func clusters(raw []rawCause) []Cluster {
	byKey := map[string]*Cluster{}
	var order []string
	for _, c := range raw {
		k := c.tool + "|" + c.key
		cl, ok := byKey[k]
		if !ok {
			cl = &Cluster{Key: c.key, Tool: c.tool}
			byKey[k] = cl
			order = append(order, k)
		}
		cl.Count++
		cl.TotalMS += c.ms
		cl.ResultBytes += c.bytes
	}
	out := make([]Cluster, 0, len(order))
	for _, k := range order {
		out = append(out, *byKey[k])
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ResultBytes > out[j].ResultBytes })
	return out
}

// markHeavies flags outlier turns: cost at least three times the session
// median. That is the click target the map exists for.
func markHeavies(run *Run) {
	costs := make([]float64, 0, len(run.Turns))
	for _, tr := range run.Turns {
		if tr.Cost > 0 {
			costs = append(costs, tr.Cost)
		}
	}
	if len(costs) >= 3 {
		sort.Float64s(costs)
		median := costs[len(costs)/2]
		for i := range run.Turns {
			if run.Turns[i].Cost >= 3*median && run.Turns[i].Cost > 0 {
				run.Turns[i].Heavy = true
				run.Heaviest = append(run.Heaviest, run.Turns[i].Turn)
			}
		}
	}

	// Run-wide top causes, so the front page answers before any click.
	var all []rawCause
	for i := range run.Turns {
		all = append(all, run.Turns[i].toolAccum...)
	}
	run.TopCauses = topCauses(all, 5)
	run.TopTools = clusters(all)
	if len(run.TopTools) > 5 {
		run.TopTools = run.TopTools[:5]
	}
}

// DefaultPath returns the newest trace under the OS cache dir, where agents
// keep them. Empty when no trace exists yet.
func DefaultPath() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	dir = filepath.Join(dir, "axon", "trace")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	best, bestMod := "", time.Time{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		// A file removed since ReadDir has no info; it is skipped.
		if info, err := e.Info(); err == nil && info.ModTime().After(bestMod) {
			best, bestMod = filepath.Join(dir, e.Name()), info.ModTime()
		}
	}
	return best
}

// String renders the run as a short human summary, for the terminal answer.
func (r *Run) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s — cost $%.4f, %d↑ %d↓ tokens, %d requests, model %s, tools %s, span %s\n",
		displayPath(r.Trace), r.Totals.Cost, r.Totals.PromptTokens, r.Totals.CompletionTokens,
		r.Totals.Requests, dur(r.Totals.ModelMS), dur(r.Totals.ToolMS), dur(r.Totals.SpanMS))
	if len(r.Heaviest) > 0 {
		fmt.Fprintf(&b, "heaviest turns: %v\n", r.Heaviest)
	}
	for _, c := range r.TopCauses {
		fmt.Fprintf(&b, "  %-24s %6.1fKB across %d calls\n", c.Key, float64(c.Bytes)/1024, c.Count)
	}
	return b.String()
}

func displayPath(p string) string {
	if i := strings.LastIndexByte(p, filepath.Separator); i >= 0 {
		return p[i+1:]
	}
	return p
}

func dur(ms int64) string {
	if ms <= 0 {
		return "0s"
	}
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	return fmt.Sprintf("%.1fs", float64(ms)/1000)
}
