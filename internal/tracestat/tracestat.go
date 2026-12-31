// Package tracestat answers "what did that trace actually cost and do" from
// the JSONL lines ui.TraceLog writes: usage lines carry the token and cost
// accounting, tool_call and tool_result/tool_error lines carry the work,
// session and run lines carry the identity of the run.
//
// Pairing rule, matching internal/costmap: a tool call is opened by a
// tool_call event with an id and closed by the tool_result or tool_error
// event with the same id. Duration is measured from the call's timestamp to
// the result's. Unfinished calls (a crash mid-tool) count as calls but have
// no duration; every failed call id counts as an error exactly once, even
// when its open line was lost to a torn log.
package tracestat

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"
)

// TraceSummary is one parsed trace: the run's identity, its token and cost
// totals, and where the wall time went.
//
// JSON units: wall_time and every duration field are Go time.Duration values
// — nanoseconds, matching what json.Marshal writes for a time.Duration
// (int64 ns). Human formatting belongs to the terminal renderer.
type TraceSummary struct {
	SessionID        string              `json:"session_id,omitempty"`
	Model            string              `json:"model,omitempty"`
	CWD              string              `json:"cwd,omitempty"`
	WallTime         time.Duration       `json:"wall_time"`
	APICalls         int                 `json:"api_calls"`
	PromptTokens     int                 `json:"prompt_tokens"`
	CompletionTokens int                 `json:"completion_tokens"`
	CachedTokens     int                 `json:"cached_tokens"`
	TotalCost        float64             `json:"total_cost"`
	ErrorCount       int                 `json:"error_count"`
	Tools            map[string]ToolStat `json:"tools"`
	Slowest          []SlowCall          `json:"slowest,omitempty"`
}

// ToolStat aggregates every call of one tool name. AvgDuration is over the
// calls that finished and were timed (Timed), not over Count: an unfinished
// call has no duration and must not dilute the average.
type ToolStat struct {
	Count         int           `json:"count"`
	Errors        int           `json:"errors"`
	Timed         int           `json:"timed"`
	TotalDuration time.Duration `json:"total_duration"`
	AvgDuration   time.Duration `json:"avg_duration"`
}

// SlowCall is one individual tool call, for the slowest ranking.
type SlowCall struct {
	Tool     string        `json:"tool"`
	Duration time.Duration `json:"duration"`
	Error    bool          `json:"error,omitempty"`
}

// Trace line shapes, mirroring internal/ui's traceLine. Only the fields the
// summary needs are declared; JSON decoding ignores the rest.
type summaryLine struct {
	Time    time.Time `json:"time"`
	Kind    string    `json:"kind"`
	Session *struct {
		ID    string `json:"id"`
		Cwd   string `json:"cwd"`
		Model string `json:"model"`
	} `json:"session"`
	Run *struct {
		Model string `json:"model"`
		Cwd   string `json:"cwd"`
	} `json:"run"`
	Tool *struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Result string `json:"result"`
	} `json:"tool"`
	Usage *struct {
		PromptTokens     int     `json:"prompt_tokens"`
		CompletionTokens int     `json:"completion_tokens"`
		CachedTokens     int     `json:"cached_tokens"`
		Cost             float64 `json:"cost"`
	} `json:"usage"`
}

const slowestKept = 3

// SummarizeTrace reads a JSONL trace stream and summarizes it. Blank and
// malformed lines are skipped — a torn line must not cost the whole session's
// answer — but zero valid events is an error, as is an I/O failure.
func SummarizeTrace(r io.Reader) (*TraceSummary, error) {
	t := tally{
		sum:    &TraceSummary{Tools: map[string]ToolStat{}},
		open:   map[string]openCall{},
		closed: map[string]bool{},
	}
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 64*1024*1024)
	for scanner.Scan() {
		if l, ok := parseLine(scanner.Bytes()); ok {
			t.add(l)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("reading trace: %w", err)
	}
	if t.events == 0 {
		return nil, fmt.Errorf("no valid trace events found")
	}
	return t.summary(), nil
}

// parseLine decodes one trace line; ok is false for anything that is not a
// trace event.
func parseLine(raw []byte) (l summaryLine, ok bool) {
	raw = bytes.TrimSpace(raw)
	if !bytes.Contains(raw, []byte(`"kind"`)) || json.Unmarshal(raw, &l) != nil {
		return l, false
	}
	return l, summaryKinds[l.Kind]
}

// tally accumulates a summary line by line.
type tally struct {
	sum         *TraceSummary
	first, last time.Time
	events      int
	apiCalls    int
	usageLines  int
	open        map[string]openCall // tool calls not closed yet, by id
	closed      map[string]bool
}

type openCall struct {
	name string
	at   time.Time
}

func (t *tally) add(l summaryLine) {
	t.events++
	t.span(l.Time)
	switch l.Kind {
	case "run", "session_start", "session_end":
		t.identify(l)
	case "api_call":
		t.apiCalls++
	case "usage":
		t.use(l)
	case "tool_call":
		t.openTool(l)
	case "tool_result":
		t.closeTool(l, false)
	case "tool_error":
		t.closeTool(l, true)
	case "error":
		t.sum.ErrorCount++
	}
}

func (t *tally) span(at time.Time) {
	if at.IsZero() {
		return
	}
	if t.first.IsZero() || at.Before(t.first) {
		t.first = at
	}
	if at.After(t.last) {
		t.last = at
	}
}

// identify records who ran where. A run line is authoritative; a session line
// only fills what is still unknown.
func (t *tally) identify(l summaryLine) {
	if l.Kind == "run" {
		if l.Run != nil {
			t.sum.Model = cmp.Or(l.Run.Model, t.sum.Model)
			t.sum.CWD = cmp.Or(l.Run.Cwd, t.sum.CWD)
		}
		return
	}
	if l.Session != nil {
		t.sum.SessionID = cmp.Or(t.sum.SessionID, l.Session.ID)
		t.sum.Model = cmp.Or(t.sum.Model, l.Session.Model)
		t.sum.CWD = cmp.Or(t.sum.CWD, l.Session.Cwd)
	}
}

func (t *tally) use(l summaryLine) {
	if l.Usage == nil {
		return
	}
	t.usageLines++
	t.sum.PromptTokens += l.Usage.PromptTokens
	t.sum.CompletionTokens += l.Usage.CompletionTokens
	t.sum.CachedTokens += l.Usage.CachedTokens
	t.sum.TotalCost += l.Usage.Cost
}

// openTool counts a call the moment it is opened: a crash mid-tool is still
// work attempted. A repeated open for one id, whether still open or already
// closed, is a replayed or torn log line and not a second call.
func (t *tally) openTool(l summaryLine) {
	if l.Tool == nil || l.Tool.ID == "" || t.closed[l.Tool.ID] {
		return
	}
	if _, already := t.open[l.Tool.ID]; already {
		return
	}
	t.sum.Tools[l.Tool.Name] = openedToolStat(t.sum.Tools[l.Tool.Name])
	t.open[l.Tool.ID] = openCall{name: l.Tool.Name, at: l.Time}
}

func (t *tally) closeTool(l summaryLine, failed bool) {
	hasID := l.Tool != nil && l.Tool.ID != ""
	if hasID && t.closed[l.Tool.ID] {
		return // a duplicate close: one failure stays one error
	}
	if failed {
		// Counted even when the tool object or the call line was lost to a
		// torn log and nothing can be paired: it is still a failure.
		t.sum.ErrorCount++
	}
	if !hasID {
		return
	}
	t.closed[l.Tool.ID] = true
	call, ok := t.open[l.Tool.ID]
	if !ok {
		return // no count, no duration, no ranking
	}
	delete(t.open, l.Tool.ID)
	var took time.Duration
	timed := !call.at.IsZero() && !l.Time.IsZero() && !l.Time.Before(call.at)
	if timed {
		took = l.Time.Sub(call.at)
		t.sum.noteSlow(call.name, took, failed)
	}
	t.sum.Tools[call.name] = closedToolStat(t.sum.Tools[call.name], took, timed, failed)
}

func (t *tally) summary() *TraceSummary {
	t.sum.APICalls = t.apiCalls
	if t.apiCalls == 0 {
		// Providers that record usage without api_call events still get an
		// honest call count.
		t.sum.APICalls = t.usageLines
	}
	t.sum.WallTime = t.last.Sub(t.first)
	return t.sum
}

// summaryKinds is the set of kinds a trace line may legitimately carry, the
// names ui.TraceLog writes. Anything else ("kind":null, an unknown kind) is
// not an event: it is skipped, so a file of noise still errors as
// zero-valid-events instead of inventing a summary.
var summaryKinds = map[string]bool{
	"run": true, "session_start": true, "session_end": true,
	"turn_start": true, "turn_end": true, "user_input": true,
	"api_call": true, "token": true, "reasoning": true,
	"assistant_end": true, "tool_arg_delta": true, "tool_call": true,
	"tool_result": true, "tool_error": true, "usage": true,
	"prune_start": true, "prune_end": true, "info": true,
	"error": true, "tool_progress": true,
}

// openedToolStat counts a call the moment it is opened. Duration is unknown
// until close, so it stays out of the totals until then: averages are over
// calls that actually finished and were timed, not diluted by untimed ones.
func openedToolStat(st ToolStat) ToolStat {
	st.Count++
	return st
}

// closedToolStat books a finished call against the aggregates. timed says
// whether both timestamps were real and ordered — a legitimate 0ms call is
// still timed; a close with a missing or reversed timestamp is not, and is
// left out of totals and averages entirely.
func closedToolStat(st ToolStat, dur time.Duration, timed, err bool) ToolStat {
	if timed {
		st.Timed++
		st.TotalDuration += dur
		st.AvgDuration = st.TotalDuration / time.Duration(st.Timed)
	}
	if err {
		st.Errors++
	}
	return st
}

// noteSlow inserts a finished, timed call into the top-slowest ranking,
// keeping it sorted descending and capped at slowestKept entries. Untimed
// calls (unfinished, or phantom closes) never enter it.
func (s *TraceSummary) noteSlow(tool string, dur time.Duration, err bool) {
	sc := SlowCall{Tool: tool, Duration: dur, Error: err}
	if len(s.Slowest) < slowestKept {
		s.Slowest = append(s.Slowest, sc)
		sortSlow(s.Slowest)
		return
	}
	if dur <= s.Slowest[len(s.Slowest)-1].Duration {
		return
	}
	s.Slowest[len(s.Slowest)-1] = sc
	sortSlow(s.Slowest)
}

func sortSlow(calls []SlowCall) {
	for i := 1; i < len(calls); i++ {
		for j := i; j > 0 && calls[j].Duration > calls[j-1].Duration; j-- {
			calls[j], calls[j-1] = calls[j-1], calls[j]
		}
	}
}

// SummarizeTraceFile summarizes a trace JSONL file from disk.
func SummarizeTraceFile(path string) (*TraceSummary, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return SummarizeTrace(f)
}
