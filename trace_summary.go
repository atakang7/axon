// trace_summary.go answers "what did that trace actually cost and do" from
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
package axon

import (
	"bufio"
	"bytes"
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
	s := &TraceSummary{Tools: map[string]ToolStat{}}
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 64*1024*1024)

	valid := 0
	var first, last time.Time
	var opens = map[string]summaryToolOpen{}
	closed := map[string]bool{}
	// usageSeen tracks usage lines: providers that record usage without
	// api_call events still get an honest call count.
	usageSeen := 0
	apiSeen := 0

	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		if !bytes.Contains(line, []byte(`"kind"`)) {
			continue
		}
		var t summaryLine
		if err := json.Unmarshal(line, &t); err != nil {
			continue
		}
		if !summaryKinds[t.Kind] {
			// Not a trace event: "kind":null or an unknown kind is skipped
			// rather than counted, so zero-real-events traces still error.
			continue
		}
		valid++
		if !t.Time.IsZero() {
			if first.IsZero() || t.Time.Before(first) {
				first = t.Time
			}
			if t.Time.After(last) {
				last = t.Time
			}
		}

		switch t.Kind {
		case "run":
			if t.Run != nil {
				if t.Run.Model != "" {
					s.Model = t.Run.Model
				}
				if t.Run.Cwd != "" {
					s.CWD = t.Run.Cwd
				}
			}
		case "session_start", "session_end":
			if t.Session != nil {
				if s.SessionID == "" && t.Session.ID != "" {
					s.SessionID = t.Session.ID
				}
				if s.Model == "" && t.Session.Model != "" {
					s.Model = t.Session.Model
				}
				if s.CWD == "" && t.Session.Cwd != "" {
					s.CWD = t.Session.Cwd
				}
			}
		case "api_call":
			apiSeen++
		case "usage":
			if t.Usage != nil {
				usageSeen++
				s.PromptTokens += t.Usage.PromptTokens
				s.CompletionTokens += t.Usage.CompletionTokens
				s.CachedTokens += t.Usage.CachedTokens
				s.TotalCost += t.Usage.Cost
			}
		case "tool_call":
			if t.Tool == nil || t.Tool.ID == "" {
				continue
			}
			if _, already := opens[t.Tool.ID]; already || closed[t.Tool.ID] {
				// A repeated open for one id — whether it is still open or
				// has already closed — is a replayed or torn log line, not
				// two calls: it must not raise Count twice.
				continue
			}
			// A call counts the moment it is opened: a crash mid-tool is
			// still work attempted.
			s.Tools[t.Tool.Name] = openedToolStat(s.Tools[t.Tool.Name])
			opens[t.Tool.ID] = summaryToolOpen{name: t.Tool.Name, at: t.Time}
		case "tool_result", "tool_error":
			err := t.Kind == "tool_error"
			if t.Tool == nil || t.Tool.ID == "" {
				// A failure that lost its tool object, or its id, still
				// counts as one — even though nothing can be paired.
				if err {
					s.ErrorCount++
				}
				continue
			}
			o, open := opens[t.Tool.ID]
			if closed[t.Tool.ID] {
				// Duplicate close: the id already had its one close. Adding
				// nothing keeps one failure one error, and one call one call.
				continue
			}
			if !open {
				// Orphan close: the call line was lost to a torn log. Nothing
				// can be paired — no count, no duration, no ranking. But an
				// orphan failure is still a failure.
				closed[t.Tool.ID] = true
				if err {
					s.ErrorCount++
				}
				continue
			}
			delete(opens, t.Tool.ID)
			closed[t.Tool.ID] = true
			dur := time.Duration(0)
			timed := !o.at.IsZero() && !t.Time.IsZero() && !t.Time.Before(o.at)
			if timed {
				dur = t.Time.Sub(o.at)
			}
			s.Tools[o.name] = closedToolStat(s.Tools[o.name], dur, timed, err)
			if err {
				s.ErrorCount++
			}
			if timed {
				s.noteSlow(o.name, dur, err)
			}
		case "error":
			s.ErrorCount++
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("reading trace: %w", err)
	}
	if valid == 0 {
		return nil, fmt.Errorf("no valid trace events found")
	}
	s.APICalls = apiSeen
	if apiSeen == 0 && usageSeen > 0 {
		s.APICalls = usageSeen
	}
	// Unfinished calls were already counted at tool_call time; nothing is
	// invented here for the ones that never closed.
	if !first.IsZero() && !last.IsZero() && last.After(first) {
		s.WallTime = last.Sub(first)
	}
	return s, nil
}

type summaryToolOpen struct {
	name string
	at   time.Time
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
