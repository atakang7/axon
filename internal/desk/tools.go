package desk

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/tool"
)

// Toolset bundles Axon Voice's direct computer, audio, browser, visual
// and web capabilities into loosely-coupled tool definitions + execution.
type Toolset struct {
	Audio   AudioController
	Desktop DesktopController
	Browser *BrowserBridge
	Web     *WebLookup
	Vision  VisionChecker
	// Send gives the user a file where they are, when that is not here.
	Send func(ctx context.Context, path string) error
	// Reach does a tool at another of the user's machines: the one named, or the
	// one they are at. It is false when that is this one. nil: only this one.
	Reach func(ctx context.Context, machine, toolName, rawArgs string) (result, receipt string, there bool)
	// ConnectPhone begins connecting the user's phone and returns what they
	// have to do now. The rest goes on by itself.
	// messages asks for a chat app instead of the phone's browser.
	ConnectPhone func(messages, again bool) (string, error)
	// ConnectComputer does the same for another computer of theirs.
	ConnectComputer func() string
}

// NewDefaultToolset creates a Toolset wired to the current OS's native adapters.
func NewDefaultToolset(vision VisionChecker) *Toolset {
	desk := NewPlatformDesktop()
	return &Toolset{
		Audio:   NewPlatformAudio(),
		Desktop: desk,
		Browser: NewBrowserBridge(desk),
		Web:     NewWebLookup(),
		Vision:  vision,
	}
}

// Definitions returns the 6 direct PC/Browser/Web tools offered to Voice.
func (ts *Toolset) Definitions() []tool.Def {
	tools := slices.Clip(deskTools)
	if ts.ConnectPhone != nil {
		tools = append(tools, tool.Def{
			Name:        "connect_phone",
			Description: "Connect the user's phone, so that they can talk to you there and see their work. It shows a code on this computer's screen that they point the phone at, over their own private network. Only when they ask for it.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"messages": map[string]any{"type": "boolean", "description": "Set true only if they ask for a chat app, such as Telegram. That needs an account there. Being told while Axon is closed on the phone needs no chat"},
					"again":    map[string]any{"type": "boolean", "description": "Only with messages: true if a chat is connected and they want another one instead"},
				},
			},
		})
	}
	if ts.ConnectComputer != nil {
		tools = append(tools, tool.Def{
			Name:        "connect_computer",
			Description: "Connect another computer of the user's, so that Axon is one across both. It opens what is needed, watches, and tells them each next step itself. Only when they ask for it.",
			Parameters:  map[string]any{"type": "object", "properties": map[string]any{}},
		})
	}
	if ts.Send == nil {
		return tools
	}
	return append(tools, tool.Def{
		Name:        "send_to_phone",
		Description: "Send the user a picture of their computer's screen, or a picture or file from it, in the chat they are writing from. Use it when they want to see or have it, not when they ask about it.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"machine": whichMachine,
				"path":    map[string]any{"type": "string", "description": "Full path of the file, or 'screen' for a picture of the screen now"},
			},
			"required": []string{"path"},
		},
	})
}

// whichMachine is on every tool that touches a computer.
var whichMachine = map[string]any{"type": "string", "description": "Leave out for the computer the user is at, or was at last. Set it only if they name another of their computers"}

var deskTools = []tool.Def{
	{
		Name:        "pc_audio",
		Description: "Control PC speakers & media keys, and VERIFY via hardware peak meter whether audio is physically playing right now.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"machine":        whichMachine,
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
				"machine": whichMachine,
				"action":  map[string]any{"type": "string", "enum": []string{"list_windows", "focus_window", "close_window", "open", "get_clipboard", "set_clipboard"}},
				"target":  map[string]any{"type": "string", "description": "Window title substring, URL, file/app path, or clipboard text"},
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
				"machine":        whichMachine,
				"action":         map[string]any{"type": "string", "enum": []string{"list_tabs", "open_url", "focus_tab", "play", "pause", "toggle", "fullscreen", "max_quality", "media_status", "eval_js"}},
				"url":            map[string]any{"type": "string", "description": "URL for open_url"},
				"tab_id":         map[string]any{"type": "integer", "description": "Optional: the pageId from list_tabs. Leave out for the tab that plays or was used last"},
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
				"machine":  whichMachine,
				"question": map[string]any{"type": "string", "description": "What to check or read on the screen"},
			},
		},
	},
	{
		Name:        "pc_check",
		Description: "Check if a local/remote TCP port is up or run a fast (<12s) guarded shell inspection/control command.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"machine":      whichMachine,
				"action":       map[string]any{"type": "string", "enum": []string{"check_port", "quick_exec"}},
				"port_or_addr": map[string]any{"type": "string", "description": "Port or host:port for check_port (e.g. '4322' or '127.0.0.1:3000')"},
				"command":      map[string]any{"type": "string", "description": "Fast shell command for quick_exec"},
				"cwd":          map[string]any{"type": "string", "description": "Optional working directory for quick_exec"},
				"confirmed":    map[string]any{"type": "boolean", "description": "Set true ONLY if the user explicitly confirmed a destructive command"},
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

// CanHandle reports whether toolName belongs to Toolset.
func (ts *Toolset) CanHandle(toolName string) bool {
	switch toolName {
	case "pc_audio", "pc_apps", "browser_act", "inspect_visual", "pc_check", "web_lookup", "send_to_phone", "connect_phone", "connect_computer":
		return true
	}
	return false
}

// Execute runs one desk tool and returns (jsonResult, humanReceipt).
func (ts *Toolset) Execute(ctx context.Context, toolName, rawArgs string) (string, string) {
	switch toolName {
	case "pc_audio", "pc_apps", "browser_act", "inspect_visual", "pc_check", "send_to_phone":
		var at struct {
			Machine string `json:"machine"`
		}
		_ = json.Unmarshal([]byte(rawArgs), &at)
		if ts.Reach != nil {
			if result, receipt, there := ts.Reach(ctx, at.Machine, toolName, rawArgs); there {
				return result, receipt
			}
		}
	}
	switch toolName {
	case "connect_computer":
		if ts.ConnectComputer == nil {
			return `{"error":"they have to be at the computer for this"}`, "connect_computer unavailable"
		}
		b, _ := json.Marshal(map[string]any{"begun": true, "connected": false, "tell_the_user": ts.ConnectComputer()})
		return string(b), "began connecting a computer"

	case "connect_phone":
		var in struct {
			Messages bool `json:"messages"`
			Again    bool `json:"again"`
		}
		_ = json.Unmarshal([]byte(rawArgs), &in)
		if ts.ConnectPhone == nil {
			return `{"error":"they have to be at the computer for this"}`, "connect_phone unavailable"
		}
		next, err := ts.ConnectPhone(in.Messages, in.Again)
		if err != nil {
			return errJSON(err), "connect_phone: " + err.Error()
		}
		b, _ := json.Marshal(map[string]any{"begun": true, "connected": false, "tell_the_user": next})
		return string(b), "began connecting the phone"

	case "send_to_phone":
		var in struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal([]byte(rawArgs), &in); err != nil {
			return errJSON(err), "send_to_phone bad args"
		}
		if ts.Send == nil {
			return `{"error":"the user is not on their phone"}`, "send_to_phone unavailable"
		}
		path := strings.TrimSpace(in.Path)
		if strings.EqualFold(path, "screen") {
			if ts.Desktop == nil {
				return `{"error":"this machine has no screen"}`, "send_to_phone: no screen"
			}
			var err error
			if path, err = ts.Desktop.CaptureScreenPNG(""); err != nil {
				return errJSON(err), "screen capture failed: " + err.Error()
			}
		}
		if err := ts.Send(ctx, path); err != nil {
			return errJSON(err), "send_to_phone FAILED: " + err.Error()
		}
		return `{"ok":true,"sent":true}`, fmt.Sprintf("sent %s to the phone", filepath.Base(path))

	case "pc_audio":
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
			want := min(max(*in.VolumePercent, 0), 100)
			if st, err := ts.Audio.Status(); err == nil && (st.VolumePercent < want-3 || st.VolumePercent > want+3) {
				err := fmt.Errorf("the volume is still %d%%: this device did not take the change", st.VolumePercent)
				return errJSON(err), "set_volume did nothing"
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
		b, _ := json.Marshal(st)
		return string(b), fmt.Sprintf("pc_audio(%s): vol=%d%% muted=%v playing=%v peak=%.4f", act, st.VolumePercent, st.Muted, st.IsPlayingAudio, st.PeakLevel)

	case "pc_apps":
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
			b, _ := json.Marshal(wins)
			return string(b), fmt.Sprintf("listed %d windows", len(wins))
		case "focus_window":
			w, err := ts.Desktop.FocusWindow(in.Target)
			if err != nil {
				return errJSON(err), "focus_window failed: " + err.Error()
			}
			b, _ := json.Marshal(w)
			return string(b), fmt.Sprintf("focused window %q", w.Title)
		case "close_window":
			w, err := ts.Desktop.CloseWindow(in.Target)
			if err != nil {
				return errJSON(err), "close_window failed: " + err.Error()
			}
			if ts.stillOpen(ctx, w) {
				b, _ := json.Marshal(map[string]any{"closed": false, "title": w.Title, "why": "it is still open; it may be asking something first, such as whether to save"})
				return string(b), fmt.Sprintf("asked %q to close, and it is still open", w.Title)
			}
			b, _ := json.Marshal(map[string]any{"closed": true, "title": w.Title})
			return string(b), fmt.Sprintf("closed window %q", w.Title)
		case "open":
			before, berr := ts.Desktop.ListWindows()
			if err := ts.Desktop.OpenTarget(in.Target); err != nil {
				return errJSON(err), "open failed: " + err.Error()
			}
			if w, ok := ts.newInFront(ctx, before, berr); ok {
				b, _ := json.Marshal(map[string]any{"opened": in.Target, "window": w.Title})
				return string(b), fmt.Sprintf("opened %q: window %q", in.Target, w.Title)
			}
			b, _ := json.Marshal(map[string]any{"asked_to_open": in.Target, "seen": false, "note": "no new window was seen yet: do not say that it is open"})
			return string(b), fmt.Sprintf("asked to open %q, no window seen yet", in.Target)
		case "get_clipboard":
			txt, err := ts.Desktop.GetClipboard()
			if err != nil {
				return errJSON(err), "get_clipboard failed"
			}
			b, _ := json.Marshal(map[string]string{"clipboard": clipOut(txt)})
			return string(b), "read clipboard"
		case "set_clipboard":
			if err := ts.Desktop.SetClipboard(in.Target); err != nil {
				return errJSON(err), "set_clipboard failed"
			}
			if got, err := ts.Desktop.GetClipboard(); err == nil && plainLines(got) != plainLines(in.Target) {
				return `{"error":"the clipboard holds something else: another program may have taken it"}`, "set_clipboard did nothing"
			}
			return `{"ok":true}`, "updated clipboard"
		default:
			return `{"error":"unknown pc_apps action"}`, "unknown pc_apps action"
		}

	case "browser_act":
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
			res, err := ts.Browser.Call(ctx, "focus_tab", onPage(in.TabID, nil), 5000)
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
			res, err := ts.Browser.Call(ctx, "evaluate_script", onPage(in.TabID, map[string]any{"function": in.JS}), 7000)
			if err != nil {
				return errJSON(err), "eval_js failed: " + err.Error()
			}
			return string(res), "evaluated browser JS"
		default:
			return `{"error":"unknown browser_act action"}`, "unknown browser_act action"
		}

	case "inspect_visual":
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
		b, _ := json.Marshal(map[string]string{"screenshot_path": pngPath, "observation": desc})
		return string(b), "captured & inspected live screen"

	case "pc_check":
		var in struct {
			Action     string `json:"action"`
			PortOrAddr string `json:"port_or_addr"`
			Command    string `json:"command"`
			Cwd        string `json:"cwd"`
			Confirmed  bool   `json:"confirmed"`
		}
		if err := json.Unmarshal([]byte(rawArgs), &in); err != nil {
			return errJSON(err), "pc_check bad args"
		}
		switch strings.ToLower(strings.TrimSpace(in.Action)) {
		case "check_port":
			st := CheckPort(in.PortOrAddr, 1500*time.Millisecond)
			b, _ := json.Marshal(st)
			return string(b), fmt.Sprintf("checked %s (reachable=%v)", st.Address, st.Reachable)
		case "quick_exec":
			res, err := QuickExec(ctx, in.Command, in.Cwd, in.Confirmed)
			if err != nil {
				return errJSON(err), "quick_exec blocked/failed: " + err.Error()
			}
			b, _ := json.Marshal(res)
			return string(b), fmt.Sprintf("quick_exec exit=%d (%s)", res.ExitCode, res.Duration)
		default:
			return `{"error":"unknown pc_check action"}`, "unknown pc_check action"
		}

	case "web_lookup":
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
			b, _ := json.Marshal(hits)
			return string(b), fmt.Sprintf("searched web for %q (%d hits)", in.Query, len(hits))
		case "read_url":
			txt, err := w.ReadURL(ctx, in.URL, 6000)
			if err != nil {
				return errJSON(err), "read_url failed: " + err.Error()
			}
			b, _ := json.Marshal(map[string]string{"url": in.URL, "content": txt})
			return string(b), fmt.Sprintf("read URL %q", in.URL)
		default:
			return `{"error":"unknown web_lookup action"}`, "unknown web_lookup action"
		}
	}
	return `{"error":"unknown desk tool"}`, "unknown desk tool " + toolName
}

func errJSON(err error) string {
	b, _ := json.Marshal(map[string]string{"error": err.Error()})
	return string(b)
}
