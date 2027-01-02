package pchelper

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Linux: PulseAudio or PipeWire through pactl, media players through playerctl,
// and X11 or Wayland through the usual small programs. What is missing is named
// in the error, so it can be installed.

func NewPlatformAudio() AudioController     { return linuxAudio{} }
func NewPlatformDesktop() DesktopController { return linuxDesktop{} }

// HasDesktop reports whether someone could be sitting at this machine.
func HasDesktop() bool { return os.Getenv("DISPLAY") != "" || wayland() }

func wayland() bool { return os.Getenv("WAYLAND_DISPLAY") != "" }

type linuxAudio struct{}

const speaker = "@DEFAULT_SINK@"

func pactl(args ...string) (string, error) {
	if _, err := firstInstalled("sound control", "pactl"); err != nil {
		return "", err
	}
	return ask("", "env", append([]string{"LC_ALL=C", "pactl"}, args...)...)
}

func (linuxAudio) Status() (AudioStatus, error) {
	vol, err := pactl("get-sink-volume", speaker)
	if err != nil {
		return AudioStatus{}, err
	}
	n, err := parsePercent(vol)
	if err != nil {
		return AudioStatus{}, err
	}
	muted, err := pactl("get-sink-mute", speaker)
	if err != nil {
		return AudioStatus{}, err
	}
	sinks, err := pactl("list", "short", "sinks")
	if err != nil {
		return AudioStatus{}, err
	}
	return AudioStatus{VolumePercent: n, Muted: strings.Contains(muted, "yes"), IsPlayingAudio: strings.Contains(sinks, "RUNNING")}, nil
}

func (linuxAudio) SetVolume(p int) error {
	_, err := pactl("set-sink-volume", speaker, strconv.Itoa(min(100, max(0, p)))+"%")
	return err
}

func (linuxAudio) SetMuted(muted bool) error {
	_, err := pactl("set-sink-mute", speaker, map[bool]string{true: "1", false: "0"}[muted])
	return err
}

func (a linuxAudio) MediaKey(action string) error {
	verb := map[string]string{"play_pause": "play-pause", "next": "next", "prev": "previous", "stop": "stop"}[action]
	switch {
	case verb != "":
		if _, err := firstInstalled("media control", "playerctl"); err != nil {
			return err
		}
		_, err := ask("", "playerctl", verb)
		return err
	case action == "mute":
		_, err := pactl("set-sink-mute", speaker, "toggle")
		return err
	case action == "vol_up", action == "vol_down":
		st, err := a.Status()
		if err != nil {
			return err
		}
		return a.SetVolume(st.VolumePercent + map[string]int{"vol_up": 2, "vol_down": -2}[action])
	}
	return fmt.Errorf("unknown media action %q", action)
}

type linuxDesktop struct{}

func (linuxDesktop) ListWindows() ([]WindowInfo, error) {
	if _, err := firstInstalled("window control", "wmctrl"); err != nil {
		return nil, err
	}
	out, err := ask("", "wmctrl", "-lp")
	if err != nil {
		return nil, err
	}
	var active uint64
	if id, err := ask("", "xdotool", "getactivewindow"); err == nil {
		active, _ = strconv.ParseUint(strings.TrimSpace(id), 10, 64)
	}
	return parseWmctrl(out, active), nil
}

func (d linuxDesktop) onWindow(find func([]WindowInfo, string) (WindowInfo, error), query, flag string) (WindowInfo, error) {
	list, err := d.ListWindows()
	if err != nil {
		return WindowInfo{}, err
	}
	w, err := find(list, query)
	if err != nil {
		return w, err
	}
	_, err = ask("", "wmctrl", "-i", flag, fmt.Sprintf("0x%08x", w.Handle))
	return w, err
}

func (d linuxDesktop) FocusWindow(q string) (WindowInfo, error) {
	w, err := d.onWindow(findWindow, q, "-a")
	w.Active = err == nil
	return w, err
}
func (d linuxDesktop) CloseWindow(q string) (WindowInfo, error) {
	return d.onWindow(windowToClose, q, "-c")
}

func (linuxDesktop) OpenTarget(target string) error {
	target, err := openable(target)
	if err != nil {
		return err
	}
	if _, err := firstInstalled("opening things", "xdg-open"); err != nil {
		return err
	}
	// xdg-open can stay as long as the program it opened: only a quick failure counts.
	cmd := exec.Command("xdg-open", target)
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("could not open %q: %w", target, err)
		}
	case <-time.After(2 * time.Second):
	}
	return nil
}

// clipboard is the program and options that read (or write) the clipboard here.
func clipboard(write bool) ([]string, error) {
	if wayland() {
		if write {
			_, err := firstInstalled("the clipboard", "wl-copy")
			return []string{"wl-copy"}, err
		}
		_, err := firstInstalled("the clipboard", "wl-paste")
		return []string{"wl-paste", "--no-newline"}, err
	}
	name, err := firstInstalled("the clipboard", "xclip", "xsel")
	if err != nil {
		return nil, err
	}
	switch {
	case name == "xsel" && write:
		return []string{"xsel", "--clipboard", "--input"}, nil
	case name == "xsel":
		return []string{"xsel", "--clipboard", "--output"}, nil
	case write:
		return []string{"xclip", "-selection", "clipboard", "-in"}, nil
	}
	return []string{"xclip", "-selection", "clipboard", "-out"}, nil
}

func (linuxDesktop) GetClipboard() (string, error) {
	c, err := clipboard(false)
	if err != nil {
		return "", err
	}
	return ask("", c[0], c[1:]...)
}

func (linuxDesktop) SetClipboard(text string) error {
	c, err := clipboard(true)
	if err != nil {
		return err
	}
	// These stay behind to serve the clipboard, so nothing may wait on their output.
	cmd := exec.Command(c[0], c[1:]...)
	cmd.Stdin = strings.NewReader(text)
	return cmd.Run()
}

func (linuxDesktop) CaptureScreenPNG(out string) (string, error) {
	tools := []string{"import", "scrot", "gnome-screenshot"}
	if wayland() {
		tools = []string{"grim", "gnome-screenshot", "spectacle"}
	}
	if !HasDesktop() {
		return "", errors.New("this machine has no screen")
	}
	name, err := firstInstalled("a screenshot", tools...)
	if err != nil {
		return "", err
	}
	path, err := shotPath(out)
	if err != nil {
		return "", err
	}
	args := map[string][]string{
		"import": {"-window", "root", "png:" + path}, "scrot": {"--overwrite", path}, "grim": {path},
		"gnome-screenshot": {"-f", path}, "spectacle": {"-b", "-n", "-o", path},
	}[name]
	if _, err := ask("", name, args...); err != nil {
		return "", err
	}
	return tookShot(path)
}

func (linuxDesktop) IdleFor() (time.Duration, error) {
	if _, err := firstInstalled("idle time", "xprintidle"); err != nil {
		return 0, err
	}
	out, err := ask("", "xprintidle")
	if err != nil {
		return 0, err
	}
	ms, err := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	return time.Duration(ms) * time.Millisecond, err
}
