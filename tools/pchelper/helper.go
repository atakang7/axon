package pchelper

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Name is what pc-helper is called in questions, rules and traces.
const Name = "pc-helper"

// Helper does things on this machine.
type Helper struct {
	Audio   AudioController
	Desktop DesktopController
	Browser *BrowserBridge
}

// New is the helper for the machine this program runs on.
func New() *Helper {
	desktop := NewPlatformDesktop()
	return &Helper{Audio: NewPlatformAudio(), Desktop: desktop, Browser: NewBrowserBridge(desktop)}
}

// Plan says in plain words what a job would do. looks is true when it only
// looks at harmless things; your clipboard and your screen are not harmless.
func (h *Helper) Plan(tool, rawArgs string) (what string, looks bool) {
	var in struct {
		Action        string `json:"action"`
		Target        string `json:"target"`
		URL           string `json:"url"`
		Command       string `json:"command"`
		VolumePercent *int   `json:"volume_percent"`
	}
	_ = json.Unmarshal([]byte(rawArgs), &in)
	act := strings.ToLower(strings.TrimSpace(in.Action))
	switch tool + " " + act {
	case "pc_audio status", "pc_apps list_windows", "pc_apps idle", "browser_act list_tabs", "browser_act media_status", "pc_check check_port":
		return "look at " + strings.ReplaceAll(act, "_", " "), true
	case "pc_audio set_volume":
		if in.VolumePercent != nil {
			return fmt.Sprintf("set the volume to %d%%", *in.VolumePercent), false
		}
	case "pc_apps open":
		return "open " + in.Target, false
	case "pc_apps focus_window":
		return "bring forward the window " + in.Target, false
	case "pc_apps close_window":
		return "close the window " + in.Target, false
	case "pc_apps get_clipboard":
		return "read your clipboard", false
	case "pc_apps set_clipboard":
		return "change your clipboard", false
	case "browser_act open_url":
		return "open " + in.URL + " in Chrome", false
	case "browser_act eval_js":
		return "run a script in a Chrome tab", false
	case "pc_check quick_exec":
		return "run `" + in.Command + "`", false
	}
	switch tool {
	case "inspect_visual":
		return "take a picture of your screen", false
	case "pc_audio":
		return "press " + strings.ReplaceAll(act, "_", " ") + " on the speakers", false
	case "browser_act":
		return "press " + strings.ReplaceAll(act, "_", " ") + " in Chrome", false
	}
	return tool + " " + act, false
}

// Do runs one job and returns (jsonResult, humanReceipt).
func (h *Helper) Do(ctx context.Context, tool, rawArgs string) (string, string) {
	switch tool {
	case "pc_audio":
		return h.pcAudio(rawArgs)
	case "pc_apps":
		return h.pcApps(rawArgs)
	case "browser_act":
		return h.browserAct(ctx, rawArgs)
	case "inspect_visual":
		return h.picture()
	case "pc_check":
		return h.pcCheck(ctx, rawArgs)
	}
	return `{"error":"pc-helper does not know this job"}`, "unknown job " + tool
}

// pcAudio controls the speakers and media keys, then reads back what is playing.
func (h *Helper) pcAudio(rawArgs string) (string, string) {
	var in struct {
		Action        string `json:"action"`
		VolumePercent *int   `json:"volume_percent"`
	}
	if err := json.Unmarshal([]byte(rawArgs), &in); err != nil {
		return errJSON(err), "pc_audio bad args"
	}
	if h.Audio == nil {
		return errJSON(fmt.Errorf("audio controller unavailable")), "pc_audio unavailable"
	}
	act := strings.ToLower(strings.TrimSpace(in.Action))
	switch act {
	case "set_volume":
		if in.VolumePercent == nil {
			return `{"error":"set_volume needs volume_percent; nothing was changed"}`, "set_volume without a number"
		}
		if err := h.Audio.SetVolume(*in.VolumePercent); err != nil {
			return errJSON(err), "set_volume failed: " + err.Error()
		}
	case "mute":
		if err := h.Audio.SetMuted(true); err != nil {
			return errJSON(err), "mute failed: " + err.Error()
		}
	case "unmute":
		if err := h.Audio.SetMuted(false); err != nil {
			return errJSON(err), "unmute failed: " + err.Error()
		}
	case "play_pause", "next", "prev", "stop":
		if err := h.Audio.MediaKey(act); err != nil {
			return errJSON(err), "media key failed: " + err.Error()
		}
		time.Sleep(180 * time.Millisecond)
	case "status":
	default:
		return `{"error":"unknown pc_audio action"}`, "unknown pc_audio action"
	}
	st, err := h.Audio.Status()
	if err != nil {
		return errJSON(err), "audio status failed: " + err.Error()
	}
	return asJSON(st), fmt.Sprintf("pc_audio(%s): vol=%d%% muted=%v playing=%v peak=%.4f", act, st.VolumePercent, st.Muted, st.IsPlayingAudio, st.PeakLevel)
}

// pcApps works on windows, launches and the clipboard.
func (h *Helper) pcApps(rawArgs string) (string, string) {
	var in struct {
		Action string `json:"action"`
		Target string `json:"target"`
	}
	if err := json.Unmarshal([]byte(rawArgs), &in); err != nil {
		return errJSON(err), "pc_apps bad args"
	}
	if h.Desktop == nil {
		return errJSON(fmt.Errorf("desktop controller unavailable")), "pc_apps unavailable"
	}
	switch strings.ToLower(strings.TrimSpace(in.Action)) {
	case "list_windows":
		wins, err := h.Desktop.ListWindows()
		if err != nil {
			return errJSON(err), "list_windows failed"
		}
		return asJSON(wins), fmt.Sprintf("listed %d windows", len(wins))
	case "focus_window":
		w, err := h.Desktop.FocusWindow(in.Target)
		if err != nil {
			return errJSON(err), "focus_window failed: " + err.Error()
		}
		return asJSON(w), fmt.Sprintf("focused window %q", w.Title)
	case "close_window":
		w, err := h.Desktop.CloseWindow(in.Target)
		if err != nil {
			return errJSON(err), "close_window failed: " + err.Error()
		}
		return asJSON(w), fmt.Sprintf("closed window %q", w.Title)
	case "open":
		if err := h.Desktop.OpenTarget(in.Target); err != nil {
			return errJSON(err), "open failed: " + err.Error()
		}
		return fmt.Sprintf(`{"ok":true,"opened":%q}`, in.Target), fmt.Sprintf("opened %q", in.Target)
	case "idle":
		idle, err := h.Desktop.IdleFor()
		if err != nil {
			return errJSON(err), "idle failed"
		}
		return asJSON(map[string]float64{"idle_seconds": idle.Seconds()}), "looked whether you are here"
	case "get_clipboard":
		txt, err := h.Desktop.GetClipboard()
		if err != nil {
			return errJSON(err), "get_clipboard failed"
		}
		return asJSON(map[string]string{"clipboard": clipOut(txt)}), "read clipboard"
	case "set_clipboard":
		if err := h.Desktop.SetClipboard(in.Target); err != nil {
			return errJSON(err), "set_clipboard failed"
		}
		return `{"ok":true}`, "updated clipboard"
	default:
		return `{"error":"unknown pc_apps action"}`, "unknown pc_apps action"
	}
}

// browserAct controls Chrome tabs and their media players.
func (h *Helper) browserAct(ctx context.Context, rawArgs string) (string, string) {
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
	if h.Browser == nil {
		return errJSON(fmt.Errorf("browser bridge unavailable")), "browser_act unavailable"
	}
	act := strings.ToLower(strings.TrimSpace(in.Action))
	vol := -1
	if in.VolumePercent != nil {
		vol = *in.VolumePercent
	}
	switch act {
	case "list_tabs":
		res, err := h.Browser.Call(ctx, "list_pages", nil, 6000)
		if err != nil {
			return errJSON(err), "list_tabs failed: " + err.Error()
		}
		return string(res), "listed Chrome tabs"
	case "open_url":
		out, err := h.Browser.OpenURL(ctx, in.URL)
		if err != nil {
			return errJSON(err), "open_url failed: " + err.Error()
		}
		return out, fmt.Sprintf("opened URL %q", in.URL)
	case "focus_tab":
		res, err := h.Browser.Call(ctx, "focus_tab", map[string]any{"tabId": in.TabID, "pageIdx": in.TabID}, 5000)
		if err != nil {
			return errJSON(err), "focus_tab failed: " + err.Error()
		}
		return string(res), fmt.Sprintf("focused tab %d", in.TabID)
	case "play", "pause", "toggle", "fullscreen", "max_quality", "media_status":
		out, err := h.Browser.MediaControl(ctx, act, vol, in.TabID)
		if err != nil {
			return errJSON(err), "browser media failed: " + err.Error()
		}
		return out, fmt.Sprintf("browser media %s", act)
	case "eval_js":
		params := map[string]any{"function": in.JS}
		if in.TabID > 0 {
			params["tabId"] = in.TabID
		}
		res, err := h.Browser.Call(ctx, "evaluate_script", params, 7000)
		if err != nil {
			return errJSON(err), "eval_js failed: " + err.Error()
		}
		return string(res), "evaluated browser JS"
	default:
		return `{"error":"unknown browser_act action"}`, "unknown browser_act action"
	}
}

// picture takes a picture of the screen and says where it is.
func (h *Helper) picture() (string, string) {
	if h.Desktop == nil {
		return errJSON(fmt.Errorf("desktop capture unavailable")), "inspect_visual unavailable"
	}
	path, err := h.Desktop.CaptureScreenPNG("")
	if err != nil {
		return errJSON(err), "screen capture failed: " + err.Error()
	}
	return asJSON(map[string]string{"screenshot_path": path}), "took a picture of the screen"
}

// pcCheck checks ports and runs quick commands.
func (h *Helper) pcCheck(ctx context.Context, rawArgs string) (string, string) {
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
		return asJSON(st), fmt.Sprintf("checked %s (reachable=%v)", st.Address, st.Reachable)
	case "quick_exec":
		res, err := QuickExec(ctx, in.Command, in.Cwd, in.Confirmed)
		if err != nil {
			return errJSON(err), "quick_exec blocked/failed: " + err.Error()
		}
		return asJSON(res), fmt.Sprintf("quick_exec exit=%d (%s)", res.ExitCode, res.Duration)
	default:
		return `{"error":"unknown pc_check action"}`, "unknown pc_check action"
	}
}

func errJSON(err error) string {
	return asJSON(map[string]string{"error": err.Error()})
}

func asJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
