package tools

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"sync"
)

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *failure        `json:"error,omitempty"`
}

type failure struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Serve offers the tools over MCP until in ends; what still runs then is stopped.
func Serve(ctx context.Context, in io.Reader, out io.Writer, version string, tools []Tool) error {
	ctx, cancel := context.WithCancel(ctx)
	var running sync.WaitGroup
	defer running.Wait()
	defer cancel()

	var mu sync.Mutex // guards out and calls
	calls := map[string]context.CancelFunc{}
	enc := json.NewEncoder(out)
	say := func(m message) {
		m.JSONRPC = "2.0"
		mu.Lock()
		defer mu.Unlock()
		_ = enc.Encode(m)
	}
	byName := map[string]Tool{}
	for _, t := range tools {
		byName[t.Name] = t
	}

	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64<<10), 64<<20)
	for sc.Scan() {
		var m message
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue
		}
		if len(m.ID) == 0 {
			var p struct {
				ID json.RawMessage `json:"requestId"`
			}
			if m.Method == "notifications/cancelled" && json.Unmarshal(m.Params, &p) == nil {
				mu.Lock()
				if stop := calls[string(p.ID)]; stop != nil {
					stop()
				}
				mu.Unlock()
			}
			continue
		}
		switch m.Method {
		case "initialize":
			var p struct {
				Version string `json:"protocolVersion"`
			}
			_ = json.Unmarshal(m.Params, &p)
			if p.Version == "" {
				p.Version = "2024-11-05"
			}
			say(message{ID: m.ID, Result: map[string]any{
				"protocolVersion": p.Version,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "axon-devices", "version": version},
			}})
		case "ping":
			say(message{ID: m.ID, Result: map[string]any{}})
		case "tools/list":
			say(message{ID: m.ID, Result: map[string]any{"tools": tools}})
		case "tools/call":
			var p struct {
				Name string          `json:"name"`
				Args json.RawMessage `json:"arguments"`
			}
			_ = json.Unmarshal(m.Params, &p)
			tool, ok := byName[p.Name]
			if !ok {
				say(message{ID: m.ID, Error: &failure{-32602, "no tool " + p.Name}})
				continue
			}
			if len(p.Args) == 0 {
				p.Args = json.RawMessage("{}")
			}
			call, stop := context.WithCancel(ctx)
			mu.Lock()
			calls[string(m.ID)] = stop
			mu.Unlock()
			running.Go(func() {
				text, err := tool.Fn(call, p.Args)
				stop()
				mu.Lock()
				delete(calls, string(m.ID))
				mu.Unlock()
				if err != nil {
					text = err.Error()
				}
				say(message{ID: m.ID, Result: map[string]any{
					"content": []map[string]string{{"type": "text", "text": text}},
					"isError": err != nil,
				}})
			})
		default:
			say(message{ID: m.ID, Error: &failure{-32601, "no method " + m.Method}})
		}
	}
	return sc.Err()
}
