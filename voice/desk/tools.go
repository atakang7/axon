package desk

import (
	"context"
	"encoding/json"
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

// Toolset bundles Axon Voice's direct computer, audio, browser, visual, timer,
// and web capabilities into loosely-coupled tool definitions + execution.
type Toolset struct {
	Audio   AudioController
	Desktop DesktopController
	Browser *BrowserBridge
	Web     *WebLookup
	Timers  TimerStore
	Vision  VisionChecker
}

// NewDefaultToolset creates a Toolset wired to the current OS's native adapters.
func NewDefaultToolset(onTimer TimerAlertFunc, vision VisionChecker) *Toolset {
	desk := NewPlatformDesktop()
	return &Toolset{
		Audio:   NewPlatformAudio(),
		Desktop: desk,
		Browser: NewBrowserBridge(desk),
		Web:     NewWebLookup(),
		Timers:  NewTimerManager(onTimer),
		Vision:  vision,
	}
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

// Execute runs one desk tool and returns (jsonResult, humanReceipt).
func (ts *Toolset) Execute(ctx context.Context, toolName, rawArgs string) (string, string) {
	switch toolName {
	case "pc_audio":
		return ts.pcAudio(rawArgs)
	case "pc_apps":
		return ts.pcApps(rawArgs)
	case "browser_act":
		return ts.browserAct(ctx, rawArgs)
	case "inspect_visual":
		return ts.inspectVisual(ctx, rawArgs)
	case "pc_check":
		return ts.pcCheck(ctx, rawArgs)
	case "web_lookup":
		return ts.webLookup(ctx, rawArgs)
	}
	return `{"error":"unknown desk tool"}`, "unknown desk tool " + toolName
}

// pcAudio controls the speakers and media keys, then reads back what is playing.
func (ts *Toolset) pcAudio(rawArgs string) (string, string) {
	var in struct {
		Action        string `json:"action"`
		VolumePercent *int   `json:"volume_percent"`
	}
	if err := json.Unmarshal([]byte(rawArgs), &in); err != nil {
		return errJSON(err), "pc_audio bad args"
	}
	if ts.Audio == nil {
		return errJSON(fmt.Errorf("audio controller unavailable")), "pc_audio unavailable"
	}
	act := strings.ToLower(strings.TrimSpace(in.Action))
	switch act {
	case "set_volume":
		if in.VolumePercent == nil {
			return `{"error":"set_volume needs volume_percent; nothing was changed"}`, "set_volume without a number"
		}
		if err := ts.Audio.SetVolume(*in.VolumePercent); err != nil {
			return errJSON(err), "set_volume failed: " + err.Error()
		}
	case "mute":
		if err := ts.Audio.SetMuted(true); err != nil {
			return errJSON(err), "mute failed: " + err.Error()
		}
	case "unmute":
		if err := ts.Audio.SetMuted(false); err != nil {
			return errJSON(err), "unmute failed: " + err.Error()
		}
	case "play_pause", "next", "prev", "stop":
		if err := ts.Audio.MediaKey(act); err != nil {
			return errJSON(err), "media key failed: " + err.Error()
		}
		time.Sleep(180 * time.Millisecond)
	case "status":
	default:
		return `{"error":"unknown pc_audio action"}`, "unknown pc_audio action"
	}
	st, err := ts.Audio.Status()
	if err != nil {
		return errJSON(err), "audio status failed: " + err.Error()
	}
	return asJSON(st), fmt.Sprintf("pc_audio(%s): vol=%d%% muted=%v playing=%v peak=%.4f", act, st.VolumePercent, st.Muted, st.IsPlayingAudio, st.PeakLevel)
}

// pcApps works on windows, launches and the clipboard.
func (ts *Toolset) pcApps(rawArgs string) (string, string) {
	var in struct {
		Action string `json:"action"`
		Target string `json:"target"`
	}
	if err := json.Unmarshal([]byte(rawArgs), &in); err != nil {
		return errJSON(err), "pc_apps bad args"
	}
	if ts.Desktop == nil {
		return errJSON(fmt.Errorf("desktop controller unavailable")), "pc_apps unavailable"
	}
	switch strings.ToLower(strings.TrimSpace(in.Action)) {
	case "list_windows":
		wins, err := ts.Desktop.ListWindows()
		if err != nil {
			return errJSON(err), "list_windows failed"
		}
		return asJSON(wins), fmt.Sprintf("listed %d windows", len(wins))
	case "focus_window":
		w, err := ts.Desktop.FocusWindow(in.Target)
		if err != nil {
			return errJSON(err), "focus_window failed: " + err.Error()
		}
		return asJSON(w), fmt.Sprintf("focused window %q", w.Title)
	case "close_window":
		w, err := ts.Desktop.CloseWindow(in.Target)
		if err != nil {
			return errJSON(err), "close_window failed: " + err.Error()
		}
		return asJSON(w), fmt.Sprintf("closed window %q", w.Title)
	case "open":
		if err := ts.Desktop.OpenTarget(in.Target); err != nil {
			return errJSON(err), "open failed: " + err.Error()
		}
		return fmt.Sprintf(`{"ok":true,"opened":%q}`, in.Target), fmt.Sprintf("opened %q", in.Target)
	case "get_clipboard":
		txt, err := ts.Desktop.GetClipboard()
		if err != nil {
			return errJSON(err), "get_clipboard failed"
		}
		return asJSON(map[string]string{"clipboard": clipOut(txt)}), "read clipboard"
	case "set_clipboard":
		if err := ts.Desktop.SetClipboard(in.Target); err != nil {
			return errJSON(err), "set_clipboard failed"
		}
		return `{"ok":true}`, "updated clipboard"
	default:
		return `{"error":"unknown pc_apps action"}`, "unknown pc_apps action"
	}
}

// browserAct controls Chrome tabs and their media players.
func (ts *Toolset) browserAct(ctx context.Context, rawArgs string) (string, string) {
	var in struct {
		Action        string `json:"action"`
		URL           string `json:"url"`
		TabID         int    `json:"tab_id"`
		VolumePercent *int   `json:"volume_percent"`
		JS            string `json:"js"`
	}
	if err := json.Unmarshal([]byte(rawArgs), &in); err != nil {
		return errJSON(err), "browser_act bad args"
	}
	if ts.Browser == nil {
		return errJSON(fmt.Errorf("browser bridge unavailable")), "browser_act unavailable"
	}
	act := strings.ToLower(strings.TrimSpace(in.Action))
	vol := -1
	if in.VolumePercent != nil {
		vol = *in.VolumePercent
	}
	switch act {
	case "list_tabs":
		res, err := ts.Browser.Call(ctx, "list_pages", nil, 6000)
		if err != nil {
			return errJSON(err), "list_tabs failed: " + err.Error()
		}
		return string(res), "listed Chrome tabs"
	case "open_url":
		out, err := ts.Browser.OpenURL(ctx, in.URL)
		if err != nil {
			return errJSON(err), "open_url failed: " + err.Error()
		}
		return out, fmt.Sprintf("opened URL %q", in.URL)
	case "focus_tab":
		res, err := ts.Browser.Call(ctx, "focus_tab", map[string]any{"tabId": in.TabID, "pageIdx": in.TabID}, 5000)
		if err != nil {
			return errJSON(err), "focus_tab failed: " + err.Error()
		}
		return string(res), fmt.Sprintf("focused tab %d", in.TabID)
	case "play", "pause", "toggle", "fullscreen", "max_quality", "media_status":
		out, err := ts.Browser.MediaControl(ctx, act, vol, in.TabID)
		if err != nil {
			return errJSON(err), "browser media failed: " + err.Error()
		}
		return out, fmt.Sprintf("browser media %s", act)
	case "eval_js":
		params := map[string]any{"function": in.JS}
		if in.TabID > 0 {
			params["tabId"] = in.TabID
		}
		res, err := ts.Browser.Call(ctx, "evaluate_script", params, 7000)
		if err != nil {
			return errJSON(err), "eval_js failed: " + err.Error()
		}
		return string(res), "evaluated browser JS"
	default:
		return `{"error":"unknown browser_act action"}`, "unknown browser_act action"
	}
}

// inspectVisual takes a screenshot and asks the vision model about it.
func (ts *Toolset) inspectVisual(ctx context.Context, rawArgs string) (string, string) {
	var in struct {
		Question string `json:"question"`
	}
	_ = json.Unmarshal([]byte(rawArgs), &in)
	if ts.Desktop == nil {
		return errJSON(fmt.Errorf("desktop capture unavailable")), "inspect_visual unavailable"
	}
	pngPath, err := ts.Desktop.CaptureScreenPNG("")
	if err != nil {
		return errJSON(err), "screen capture failed: " + err.Error()
	}
	q := strings.TrimSpace(in.Question)
	if q == "" {
		q = "Describe clearly what is currently visible on the user's screen, active windows, and any errors or media player state."
	}
	desc := ""
	if ts.Vision != nil {
		desc, err = ts.Vision(ctx, pngPath, q)
		if err != nil {
			return errJSON(err), "vision check failed: " + err.Error()
		}
	}
	return asJSON(map[string]string{"screenshot_path": pngPath, "observation": desc}), "captured & inspected live screen"
}

// pcCheck checks ports, runs quick commands and keeps timers.
func (ts *Toolset) pcCheck(ctx context.Context, rawArgs string) (string, string) {
	var in struct {
		Action     string `json:"action"`
		PortOrAddr string `json:"port_or_addr"`
		Command    string `json:"command"`
		Cwd        string `json:"cwd"`
		Confirmed  bool   `json:"confirmed"`
		Seconds    int    `json:"seconds"`
		Label      string `json:"label"`
	}
	if err := json.Unmarshal([]byte(rawArgs), &in); err != nil {
		return errJSON(err), "pc_check bad args"
	}
	switch strings.ToLower(strings.TrimSpace(in.Action)) {
	case "check_port":
		st := CheckPort(in.PortOrAddr, 1500*time.Millisecond)
		return asJSON(st), fmt.Sprintf("checked %s (reachable=%v)", st.Address, st.Reachable)
	case "quick_exec":
		res, err := QuickExec(ctx, in.Command, in.Cwd, in.Confirmed)
		if err != nil {
			return errJSON(err), "quick_exec blocked/failed: " + err.Error()
		}
		return asJSON(res), fmt.Sprintf("quick_exec exit=%d (%s)", res.ExitCode, res.Duration)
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
	default:
		return `{"error":"unknown pc_check action"}`, "unknown pc_check action"
	}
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
