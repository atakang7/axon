// Package costmap turns a saved Cortex trace JSONL into a cost-and-time
// breakdown, so the question "where did the money and the minutes go" has a
// saved-data answer. It reads only what TraceLog already writes: usage lines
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
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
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
	Calls            []Call    `json:"calls,omitempty"`
	Causes           []Cause   `json:"causes,omitempty"`
	Tools            []Cluster `json:"tools,omitempty"`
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

// Parse reads one trace JSONL. A malformed row is skipped, not fatal: one
// torn line must not cost the whole session's answer.
func Parse(path string) (*Run, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	return read(path, f)
}

func read(name string, r io.Reader) (*Run, error) {
	run := &Run{Trace: name}
	turns := map[int]*Turn{}
	var order []int

	// Pending state between events: the tool results seen since the last
	// api_call (they are the new content of the next prompt), the role and
	// elapsed of the last wire_reply (usage lines follow their reply), and
	// each open tool call waiting for its result.
	var pending []rawCause
	lastRole, lastElapsedMS := "main", int64(0)
	opens := map[string]*traceLine{}

	sc := bufio.NewScanner(r)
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

		switch t.Kind {
		case "run":
			run.Version, run.Provider, run.Model, run.Cwd = t.Run.Version, t.Run.Provider, t.Run.Model, t.Run.Cwd
			run.StartedAt = t.Time
		case "turn_start":
			get(turns, &order, t.Turn).Start = t.Time
		case "turn_end":
			get(turns, &order, t.Turn).End = t.Time
		case apiCallKind:
			pending = pending[:0]
			get(turns, &order, t.Turn).Requests++
		case "tool_call":
			if t.Tool != nil {
				opens[t.Tool.ID] = &t
			}
		case "tool_result", "tool_error":
			if t.Tool == nil {
				continue
			}
			tr := get(turns, &order, t.Turn)
			bytes_ := len(t.Tool.Result)
			// Result came first, call second is not written; the call is
			// what carries the name on a match, else the result line itself.
			caller := opens[t.Tool.ID]
			toolName := t.Tool.Name
			var args json.RawMessage
			if caller != nil {
				toolName = caller.Tool.Name
				args = caller.Tool.Args
				delete(opens, t.Tool.ID)
			}
			tr.ToolMS += elapsedBetween(caller, t.Time)
			key := clusterKey(toolName, args)
			pending = append(pending, rawCause{kind: t.Kind, tool: toolName, key: key, bytes: bytes_, result: t.Tool.Result})
			tr.toolAccum = append(tr.toolAccum, timed{at: t.Time, ms: elapsedBetween(caller, t.Time), cause: rawCause{kind: t.Kind, tool: toolName, key: key, bytes: bytes_, result: t.Tool.Result}})
		case "wire_reply":
			if t.Wire != nil {
				lastRole = orDefault(t.Wire.Role, "main")
				lastElapsedMS = t.Wire.ElapsedMS
			}
		case "usage":
			tr := get(turns, &order, t.Turn)
			u := t.Usage
			c := Call{Role: lastRole, At: t.Time, ElapsedMS: lastElapsedMS,
				PromptTokens: u.PromptTokens, CompletionTokens: u.CompletionTokens, Cost: u.Cost}
			c.NewBytes = sumBytes(pending)
			c.Causes = topCauses(pending, 3)
			tr.Cost += u.Cost
			tr.PromptTokens += u.PromptTokens
			tr.CompletionTokens += u.CompletionTokens
			tr.Requests++
			tr.ModelMS += lastElapsedMS
			tr.Calls = append(tr.Calls, c)
			// Role-specific side models (pruner, explorer) are their own
			// requests; the main agent's own request count is unchanged.
			if lastRole == "main" {
				run.Totals.Requests++
			}
			run.Totals.Cost += u.Cost
			run.Totals.PromptTokens += u.PromptTokens
			run.Totals.CompletionTokens += u.CompletionTokens
			pending = pending[:0]
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}

	run.Turns = make([]Turn, 0, len(order))
	for _, n := range order {
		tr := turns[n]
		if tr.End.IsZero() && len(tr.Calls) > 0 {
			tr.End = tr.Calls[len(tr.Calls)-1].At
		}
		if !tr.Start.IsZero() && !tr.End.IsZero() {
			tr.SpanMS = tr.End.Sub(tr.Start).Milliseconds()
		}
		tr.Causes = topCauses(tr.toolAccumAsCauses(), 5)
		tr.Tools = clusters(tr.toolAccum)
		run.Turns = append(run.Turns, *tr)
		run.Totals.ModelMS += tr.ModelMS
		run.Totals.ToolMS += tr.ToolMS
	}
	if !run.StartedAt.IsZero() && len(run.Turns) > 0 {
		run.Totals.SpanMS = run.Turns[len(run.Turns)-1].End.Sub(run.StartedAt).Milliseconds()
	}
	markHeavies(run)
	return run, nil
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
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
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

// toolAccumAsCauses feeds the turn's tool causes through the same ranking the
// per-call causes use, so a turn's table matches what clicking its cells shows.
func (t *Turn) toolAccumAsCauses() []rawCause { return t.toolAccum }

// markHeavies flags outlier turns: cost at least three times the session
// median. That is the click target the map exists for.
func markHeavies(run *Run) {
	costs := make([]float64, 0, len(run.Turns))
	for _, tr := range run.Turns {
		if tr.Cost > 0 {
			costs = append(costs, tr.Cost)
		}
	}
	if len(costs) < 3 {
		return
	}
	median := costs[len(costs)/2]
	sort.Float64s(costs)
	median = costs[len(costs)/2]
	for i := range run.Turns {
		if run.Turns[i].Cost >= 3*median && run.Turns[i].Cost > 0 {
			run.Turns[i].Heavy = true
			run.Heaviest = append(run.Heaviest, run.Turns[i].Turn)
		}
	}

	// Run-wide top causes, so the front page answers before any click.
	var all []rawCause
	for i := range run.Turns {
		all = append(all, run.Turns[i].toolAccum...)
	}
	run.TopCauses = topCauses(all, 5)
	var flat []rawCause
	for i := range run.Turns {
		flat = append(flat, run.Turns[i].toolAccum...)
	}
	run.TopTools = clusters(flat)
	if len(run.TopTools) > 5 {
		run.TopTools = run.TopTools[:5]
	}
}

// DefaultPath returns the newest trace under the OS cache dir, the same place
// ui.DefaultTracePath writes. Empty when no trace exists yet.
func DefaultPath() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	dir = filepath.Join(dir, "cortex", "trace")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	best, bestMod := "", time.Time{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if info.ModTime().After(bestMod) {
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

var _ = math.NaN
