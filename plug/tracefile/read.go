package tracefile

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	axon "github.com/atakang7/axon/v2/runtime"
)

// Open reads the trace file at path as a list of events, one JSON line each,
// in the order they happened. Files from before spans are such a list already.
func Open(path string) (io.ReadCloser, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	r := bufio.NewReaderSize(f, 1<<16)
	if head, _ := r.Peek(16); !isSpan(head) {
		return struct {
			io.Reader
			io.Closer
		}{r, f}, nil
	}
	defer f.Close()
	var spans []axon.Span
	for {
		line, err := r.ReadBytes('\n')
		var s axon.Span
		if json.Unmarshal(line, &s) == nil && s.SpanID != "" { // not one cut off by a crash
			spans = append(spans, s)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	for _, e := range events(spans) {
		if err := enc.Encode(e); err != nil {
			return nil, err
		}
	}
	return io.NopCloser(&out), nil
}

// event is one line of the list. Time and Kind come first: readers look for
// them at the start of a line.
type event struct {
	Time    time.Time      `json:"time"`
	Kind    string         `json:"kind"`
	Turn    int            `json:"turn,omitempty"`
	Text    string         `json:"text,omitempty"`
	Tool    *toolEvent     `json:"tool,omitempty"`
	Prune   map[string]any `json:"prune,omitempty"`
	Usage   *usageEvent    `json:"usage,omitempty"`
	Session *sessionEvent  `json:"session,omitempty"`
	Wire    *wireEvent     `json:"wire,omitempty"`
	Run     *runEvent      `json:"run,omitempty"`
	Err     string         `json:"err,omitempty"`
}

type toolEvent struct {
	ID     string          `json:"id"`
	Name   string          `json:"name"`
	Args   json.RawMessage `json:"args,omitempty"`
	Result string          `json:"result,omitempty"`
}

type usageEvent struct {
	PromptTokens     int     `json:"prompt_tokens"`
	CompletionTokens int     `json:"completion_tokens"`
	CachedTokens     int     `json:"cached_tokens"`
	Cost             float64 `json:"cost"`
}

type sessionEvent struct {
	ID    string `json:"id"`
	Cwd   string `json:"cwd"`
	Model string `json:"model"`
}

type wireEvent struct {
	Role      string     `json:"role"`
	ElapsedMS int64      `json:"elapsed_ms"`
	Reply     *wireReply `json:"reply,omitempty"`
	Err       string     `json:"err,omitempty"`
}

type wireReply struct {
	Content string `json:"content"`
}

type runEvent struct {
	Version  string `json:"version"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Cwd      string `json:"cwd"`
}

// events tells the spans of one agent as a list. Work inside a tool is the
// tool's; of side models only what they cost is told, since they may run at
// the same time as the agent's own.
func events(spans []axon.Span) []event {
	slices.SortStableFunc(spans, func(a, b axon.Span) int { return a.Start.Compare(b.Start) })
	known := map[string]bool{}
	for _, s := range spans {
		known[s.SpanID] = true
	}
	turns := map[string]bool{}
	for _, s := range spans {
		switch {
		case isTurn(s) && !known[s.ParentID]:
			turns[s.SpanID] = true
		case !isTurn(s) && !known[s.ParentID]:
			turns[s.ParentID] = true // still going on, or cut off
		}
	}

	var out []event
	add := func(e event) { out = append(out, e) }
	var calls []axon.Span // the agent's own model calls
	for _, s := range spans {
		if isCall(s) && turns[s.ParentID] && text(s, "axon.role") == "main" {
			calls = append(calls, s)
		}
	}
	started := map[string]bool{}
	// Each span's start and end together: of two things at the same moment,
	// what started earlier ends before the next one starts.
	for _, s := range spans {
		turn := int(number(s, "axon.turn"))
		switch {
		case isTurn(s) && turns[s.SpanID]:
			started[s.SpanID] = true
			add(event{Time: s.Start, Kind: "turn_start", Turn: turn})
			add(event{Time: s.Start, Kind: "user_input", Turn: turn, Text: messageText(s.Attributes["gen_ai.input.messages"])})
		case turns[s.ParentID] && !known[s.ParentID] && !started[s.ParentID]:
			started[s.ParentID] = true
			add(event{Time: s.Start, Kind: "turn_start", Turn: turn})
		}
		switch {
		case isCall(s) && turns[s.ParentID] && text(s, "axon.role") == "main":
			add(event{Time: s.Start, Kind: "api_call", Turn: turn})
			at := s.Start
			for _, part := range []struct{ took, kind string }{{"axon.wait_ms", ""}, {"axon.think_ms", "reasoning"}, {"axon.text_ms", "token"}, {"axon.args_ms", "tool_arg_delta"}} {
				took := number(s, part.took)
				if part.kind != "" && took > 0 {
					add(event{Time: at, Kind: part.kind, Turn: turn})
				}
				at = at.Add(time.Duration(took) * time.Millisecond)
			}
		case text(s, "gen_ai.operation.name") == "execute_tool" && turns[s.ParentID]:
			tool := toolEvent{ID: text(s, "gen_ai.tool.call.id"), Name: text(s, "gen_ai.tool.name"), Args: rawArgs(text(s, "gen_ai.tool.call.arguments"))}
			add(event{Time: s.Start, Kind: "tool_call", Turn: turn, Tool: &tool})
			done := event{Time: s.End, Kind: "tool_result", Turn: turn, Tool: &toolEvent{ID: tool.ID, Name: tool.Name, Result: text(s, "gen_ai.tool.call.result")}}
			if s.Error != "" {
				done.Kind, done.Err = "tool_error", s.Error
			}
			add(done)
		}
		if isCall(s) {
			at := s.End
			for _, c := range calls {
				if c.SpanID != s.SpanID && c.Start.Before(at) && c.End.After(at) {
					at = c.End
				}
			}
			role := text(s, "axon.role")
			add(event{Time: at, Kind: "wire_reply", Turn: turn, Wire: &wireEvent{
				Role: role, ElapsedMS: s.End.Sub(s.Start).Milliseconds(), Err: s.Error,
				Reply: &wireReply{messageText(s.Attributes["gen_ai.output.messages"])},
			}})
			if _, ok := s.Attributes["gen_ai.usage.input_tokens"]; ok {
				add(event{Time: at, Kind: "usage", Turn: turn, Usage: &usageEvent{
					PromptTokens:     int(number(s, "gen_ai.usage.input_tokens")),
					CompletionTokens: int(number(s, "gen_ai.usage.output_tokens")),
					CachedTokens:     int(number(s, "gen_ai.usage.cache_read.input_tokens")),
					Cost:             number(s, "axon.cost"),
				}})
			}
		}
	}
	for _, s := range spans {
		if turns[s.SpanID] {
			turn := int(number(s, "axon.turn"))
			for _, e := range s.Events {
				line := event{Time: e.Time, Kind: strings.TrimPrefix(e.Name, "axon."), Turn: turn}
				line.Text, _ = e.Attributes["text"].(string)
				line.Err, _ = e.Attributes["error"].(string)
				if strings.HasPrefix(line.Kind, "prune") {
					line.Prune = e.Attributes
				}
				add(line)
			}
			add(event{Time: s.End, Kind: "turn_end", Turn: turn})
		}
	}
	slices.SortStableFunc(out, func(a, b event) int { return a.Time.Compare(b.Time) })
	if len(spans) == 0 {
		return out
	}
	first := spans[0]
	cwd := first.Resource["process.working_directory"]
	var provider, model string
	if len(calls) > 0 {
		provider, model = text(calls[0], "gen_ai.provider.name"), text(calls[0], "gen_ai.request.model")
	}
	return append([]event{
		{Time: first.Start, Kind: "run", Run: &runEvent{Version: first.Resource["service.version"], Provider: provider, Model: model, Cwd: cwd}},
		{Time: first.Start, Kind: "session_start", Session: &sessionEvent{ID: text(first, "gen_ai.conversation.id"), Cwd: cwd, Model: model}},
	}, out...)
}

func isTurn(s axon.Span) bool { return text(s, "gen_ai.operation.name") == "invoke_agent" }
func isCall(s axon.Span) bool { return text(s, "gen_ai.operation.name") == "chat" }

func text(s axon.Span, key string) string {
	v, _ := s.Attributes[key].(string)
	return v
}

func number(s axon.Span, key string) float64 {
	v, _ := s.Attributes[key].(float64)
	return v
}

// rawArgs is a call's arguments as JSON, which a model may get wrong.
func rawArgs(args string) json.RawMessage {
	if args == "" || json.Valid([]byte(args)) {
		return json.RawMessage(args)
	}
	b, _ := json.Marshal(args)
	return b
}

// messageText is the text of messages in the form spans hold them.
func messageText(messages any) string {
	var out []string
	list, _ := messages.([]any)
	for _, m := range list {
		message, _ := m.(map[string]any)
		parts, _ := message["parts"].([]any)
		for _, p := range parts {
			part, _ := p.(map[string]any)
			if content, ok := part["content"].(string); ok && part["type"] == "text" {
				out = append(out, content)
			}
		}
	}
	return strings.Join(out, "\n")
}
