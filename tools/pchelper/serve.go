package pchelper

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sync"
)

// Run is `axon pc-helper`: pc-helper as a program of its own, speaking MCP on
// stdin and stdout until stdin ends.
func Run(args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("axon pc-helper: unexpected %q", args[0])
	}
	return serve(context.Background(), os.Stdin, os.Stdout, New())
}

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

// offered are the jobs Do knows.
func offered() []map[string]any {
	str := map[string]any{"type": "string"}
	num := map[string]any{"type": "integer"}
	tool := func(name, about string, props map[string]any, actions ...string) map[string]any {
		if len(actions) > 0 {
			props["action"] = map[string]any{"type": "string", "enum": actions}
		}
		return map[string]any{
			"name":        name,
			"description": about,
			"inputSchema": map[string]any{"type": "object", "properties": props},
			// Each has a job that changes something or shows something private.
			"annotations": map[string]any{"readOnlyHint": false},
		}
	}
	return []map[string]any{
		tool("pc_audio", "The speakers and media keys.", map[string]any{"volume_percent": num},
			"status", "set_volume", "mute", "unmute", "play_pause", "next", "prev", "stop"),
		tool("pc_apps", "Windows, apps, links, the clipboard and whether someone is here.", map[string]any{"target": str},
			"list_windows", "focus_window", "close_window", "open", "idle", "get_clipboard", "set_clipboard"),
		tool("browser_act", "Chrome tabs and their players.", map[string]any{"url": str, "tab_id": num, "volume_percent": num, "js": str},
			"list_tabs", "open_url", "focus_tab", "play", "pause", "toggle", "fullscreen", "max_quality", "media_status", "eval_js"),
		tool("inspect_visual", "Take a picture of the screen.", map[string]any{}),
		tool("pc_check", "Check a port or run a quick command.", map[string]any{"port_or_addr": str, "command": str, "cwd": str, "confirmed": map[string]any{"type": "boolean"}},
			"check_port", "quick_exec"),
	}
}

// serve answers until in ends; what still runs then is stopped.
func serve(ctx context.Context, in io.Reader, out io.Writer, h *Helper) error {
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
		var p struct {
			Name    string          `json:"name"`
			Args    json.RawMessage `json:"arguments"`
			Version string          `json:"protocolVersion"`
		}
		_ = json.Unmarshal(m.Params, &p)
		if len(p.Args) == 0 {
			p.Args = json.RawMessage("{}")
		}
		switch m.Method {
		case "initialize":
			if p.Version == "" {
				p.Version = "2024-11-05"
			}
			say(message{ID: m.ID, Result: map[string]any{
				"protocolVersion": p.Version,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": Name, "version": "1"},
			}})
		case "ping":
			say(message{ID: m.ID, Result: map[string]any{}})
		case "tools/list":
			say(message{ID: m.ID, Result: map[string]any{"tools": offered()}})
		case "_axon/plan":
			what, looks := h.Plan(p.Name, string(p.Args))
			say(message{ID: m.ID, Result: map[string]any{"what": what, "looks": looks}})
		case "tools/call":
			call, stop := context.WithCancel(ctx)
			mu.Lock()
			calls[string(m.ID)] = stop
			mu.Unlock()
			running.Go(func() {
				result, receipt := h.Do(call, p.Name, string(p.Args))
				stop()
				mu.Lock()
				delete(calls, string(m.ID))
				mu.Unlock()
				say(message{ID: m.ID, Result: map[string]any{
					"content": []map[string]string{{"type": "text", "text": result}},
					"_meta":   map[string]any{"axon": map[string]string{"receipt": receipt}},
				}})
			})
		default:
			say(message{ID: m.ID, Error: &failure{-32601, "no method " + m.Method}})
		}
	}
	return sc.Err()
}
