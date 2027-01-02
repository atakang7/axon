package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ToolDef is an OpenAI/OpenRouter function tool schema.
type ToolDef struct {
	Name        string
	Description string
	Parameters  map[string]any
}

// Toolset is what Voice can reach for while she talks: the web, your timers,
// and pc-helper for anything on the PC.
type Toolset struct {
	Helper Helper
	Web    *WebLookup
	Timers TimerStore
	Vision VisionChecker
}

// Helper passes a job to pc-helper.
type Helper interface {
	Do(ctx context.Context, tool, args string) (result, receipt string, err error)
}

// NewDefaultToolset creates a Toolset that sends PC jobs to helper.
func NewDefaultToolset(helper Helper, onTimer TimerAlertFunc, vision VisionChecker) *Toolset {
	return &Toolset{Helper: helper, Web: NewWebLookup(), Timers: NewTimerManager(onTimer), Vision: vision}
}

// Definitions returns the 6 direct PC/Browser/Web/Timer tools offered to Voice.
func (ts *Toolset) Definitions() []ToolDef {
	return []ToolDef{
		{
			Name:        "pc_audio",
			Description: "Control PC speakers & media keys, and VERIFY via hardware peak meter whether audio is physically playing right now.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action":         map[string]any{"type": "string", "enum": []string{"status", "set_volume", "mute", "unmute", "play_pause", "next", "prev", "stop"}},
					"volume_percent": map[string]any{"type": "integer", "description": "Target volume 0..100 when action=set_volume"},
				},
				"required": []string{"action"},
			},
		},
		{
			Name:        "pc_apps",
			Description: "List open windows, focus or close a window by title, launch a URL or local app/file, or read/write the clipboard.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action": map[string]any{"type": "string", "enum": []string{"list_windows", "focus_window", "close_window", "open", "get_clipboard", "set_clipboard"}},
					"target": map[string]any{"type": "string", "description": "Window title substring, URL, file/app path, or clipboard text"},
				},
				"required": []string{"action"},
			},
		},
		{
			Name:        "browser_act",
			Description: "Directly control Chrome tabs and HTML5 video/music players (YouTube, YouTube Music, etc.) in <50ms and verify real playback/tab state.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action":         map[string]any{"type": "string", "enum": []string{"list_tabs", "open_url", "focus_tab", "play", "pause", "toggle", "fullscreen", "max_quality", "media_status", "eval_js"}},
					"url":            map[string]any{"type": "string", "description": "URL for open_url"},
					"tab_id":         map[string]any{"type": "integer", "description": "Optional Chrome tab ID"},
					"volume_percent": map[string]any{"type": "integer", "description": "Optional player volume 0..100 (-1 to leave unchanged)"},
					"js":             map[string]any{"type": "string", "description": "JS arrow function () => ... for eval_js"},
				},
				"required": []string{"action"},
			},
		},
		{
			Name:        "inspect_visual",
			Description: "Take a fast native screenshot of the user's screen right now and inspect what is visible.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"question": map[string]any{"type": "string", "description": "What to check or read on the screen"},
				},
			},
		},
		{
			Name:        "pc_check",
			Description: "Check if a local/remote TCP port is up, run a fast (<12s) guarded shell inspection/control command, or set/cancel a spoken timer.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action":       map[string]any{"type": "string", "enum": []string{"check_port", "quick_exec", "set_timer", "list_timers", "cancel_timer"}},
					"port_or_addr": map[string]any{"type": "string", "description": "Port or host:port for check_port (e.g. '4322' or '127.0.0.1:3000')"},
					"command":      map[string]any{"type": "string", "description": "Fast shell command for quick_exec"},
					"cwd":          map[string]any{"type": "string", "description": "Optional working directory for quick_exec"},
					"confirmed":    map[string]any{"type": "boolean", "description": "Set true ONLY if the user explicitly confirmed a destructive command"},
					"seconds":      map[string]any{"type": "integer", "description": "Countdown duration in seconds for set_timer (e.g. 600 for 10 min)"},
					"label":        map[string]any{"type": "string", "description": "Timer reminder label or timer ID to cancel"},
				},
				"required": []string{"action"},
			},
		},
		{
			Name:        "web_lookup",
			Description: "Search the web or read a URL directly in ~2s to answer technical or world questions yourself without spawning a worker.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action": map[string]any{"type": "string", "enum": []string{"search", "read_url"}},
					"query":  map[string]any{"type": "string", "description": "Search query for action=search"},
					"url":    map[string]any{"type": "string", "description": "Web URL for action=read_url"},
				},
				"required": []string{"action"},
			},
		},
	}
}

// CanHandle reports whether toolName belongs to Toolset.
func (ts *Toolset) CanHandle(toolName string) bool {
	switch toolName {
	case "pc_audio", "pc_apps", "browser_act", "inspect_visual", "pc_check", "web_lookup":
		return true
	}
	return false
}

// Execute runs one tool and returns (jsonResult, humanReceipt). Everything that
// touches the PC is sent to pc-helper.
func (ts *Toolset) Execute(ctx context.Context, toolName, rawArgs string) (string, string) {
	if toolName == "web_lookup" {
		return ts.webLookup(ctx, rawArgs)
	}
	var in struct {
		Action   string `json:"action"`
		Question string `json:"question"`
	}
	_ = json.Unmarshal([]byte(rawArgs), &in)
	act := strings.ToLower(strings.TrimSpace(in.Action))
	if toolName == "pc_check" && strings.HasSuffix(strings.TrimSuffix(act, "s"), "_timer") {
		return ts.timer(act, rawArgs)
	}
	if ts.Helper == nil {
		return errJSON(errors.New("pc-helper is not reachable")), toolName + " unavailable"
	}
	out, receipt, err := ts.Helper.Do(ctx, toolName, rawArgs)
	if err != nil {
		return errJSON(err), toolName + " not done: " + err.Error()
	}
	if toolName == "inspect_visual" {
		return ts.look(ctx, out, receipt, in.Question)
	}
	return out, receipt
}

// look asks the vision model about the picture pc-helper took.
func (ts *Toolset) look(ctx context.Context, out, receipt, question string) (string, string) {
	var shot map[string]string
	if json.Unmarshal([]byte(out), &shot) != nil || shot["screenshot_path"] == "" || ts.Vision == nil {
		return out, receipt
	}
	if question = strings.TrimSpace(question); question == "" {
		question = "Describe clearly what is currently visible on the user's screen, active windows, and any errors or media player state."
	}
	desc, err := ts.Vision(ctx, shot["screenshot_path"], question)
	if err != nil {
		return errJSON(err), "vision check failed: " + err.Error()
	}
	shot["observation"] = desc
	return asJSON(shot), "captured & inspected live screen"
}

// timer sets, lists and cancels timers.
func (ts *Toolset) timer(action, rawArgs string) (string, string) {
	var in struct {
		Seconds int    `json:"seconds"`
		Label   string `json:"label"`
	}
	_ = json.Unmarshal([]byte(rawArgs), &in)
	switch action {
	case "set_timer":
		if ts.Timers == nil {
			return `{"error":"timers unavailable"}`, "set_timer unavailable"
		}
		info, err := ts.Timers.Set(time.Duration(in.Seconds)*time.Second, in.Label)
		if err != nil {
			return errJSON(err), "set_timer failed: " + err.Error()
		}
		return asJSON(info), fmt.Sprintf("set timer %q for %ds", info.Label, in.Seconds)
	case "list_timers":
		if ts.Timers == nil {
			return `[]`, "listed 0 timers"
		}
		list := ts.Timers.List()
		return asJSON(list), fmt.Sprintf("listed %d timer(s)", len(list))
	case "cancel_timer":
		if ts.Timers == nil {
			return `{"cancelled":0}`, "cancelled 0 timers"
		}
		n := ts.Timers.Cancel(in.Label)
		return fmt.Sprintf(`{"cancelled":%d}`, n), fmt.Sprintf("cancelled %d timer(s)", n)
	}
	return `{"error":"unknown timer action"}`, "unknown timer action"
}

// webLookup searches the web or reads one page.
func (ts *Toolset) webLookup(ctx context.Context, rawArgs string) (string, string) {
	var in struct {
		Action string `json:"action"`
		Query  string `json:"query"`
		URL    string `json:"url"`
	}
	if err := json.Unmarshal([]byte(rawArgs), &in); err != nil {
		return errJSON(err), "web_lookup bad args"
	}
	w := ts.Web
	if w == nil {
		w = NewWebLookup()
	}
	switch strings.ToLower(strings.TrimSpace(in.Action)) {
	case "search":
		hits, err := w.Search(ctx, in.Query, 5)
		if err != nil {
			return errJSON(err), "web search failed: " + err.Error()
		}
		return asJSON(hits), fmt.Sprintf("searched web for %q (%d hits)", in.Query, len(hits))
	case "read_url":
		txt, err := w.ReadURL(ctx, in.URL, 6000)
		if err != nil {
			return errJSON(err), "read_url failed: " + err.Error()
		}
		return asJSON(map[string]string{"url": in.URL, "content": txt}), fmt.Sprintf("read URL %q", in.URL)
	default:
		return `{"error":"unknown web_lookup action"}`, "unknown web_lookup action"
	}
}

func errJSON(err error) string {
	return asJSON(map[string]string{"error": err.Error()})
}

func asJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
