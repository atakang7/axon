package pchelper

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// macOS: everything here ships with the system. Windows and media keys need the
// user's Accessibility permission, screenshots need Screen Recording; macOS asks
// for each the first time.

func NewPlatformAudio() AudioController     { return macAudio{} }
func NewPlatformDesktop() DesktopController { return macDesktop{} }

// HasDesktop reports whether someone could be sitting at this machine.
func HasDesktop() bool { return true }

// jxa runs a JavaScript for Automation script; its run function receives args,
// so nothing the user says is ever part of the code.
func jxa(script string, args ...string) (string, error) {
	return ask("", "osascript", append([]string{"-l", "JavaScript", "-e", script}, args...)...)
}

type macAudio struct{}

func (macAudio) Status() (AudioStatus, error) {
	out, err := ask("", "osascript", "-e", `set v to get volume settings`, "-e", `((output volume of v) as text) & "," & ((output muted of v) as text)`)
	if err != nil {
		return AudioStatus{}, err
	}
	st, err := parseMacVolume(out)
	if err != nil {
		return st, err
	}
	// coreaudiod keeps the machine awake exactly while something plays.
	if held, err := ask("", "pmset", "-g", "assertions"); err == nil {
		st.IsPlayingAudio = strings.Contains(held, "coreaudiod")
	}
	return st, nil
}

func (macAudio) SetVolume(p int) error {
	_, err := ask("", "osascript", "-e", "set volume output volume "+strconv.Itoa(min(100, max(0, p))))
	return err
}

func (macAudio) SetMuted(muted bool) error {
	_, err := ask("", "osascript", "-e", "set volume output muted "+strconv.FormatBool(muted))
	return err
}

const pressMediaKey = `ObjC.import('Cocoa');
function run(argv) {
  for (const state of [0xa, 0xb]) {
    const e = $.NSEvent.otherEventWithTypeLocationModifierFlagsTimestampWindowNumberContextSubtypeData1Data2(
      14, $.NSMakePoint(0, 0), state << 8, 0, 0, $(), 8, (Number(argv[0]) << 16) | (state << 8), -1);
    $.CGEventPost(0, e.CGEvent);
  }
}`

func (a macAudio) MediaKey(action string) error {
	if key, ok := map[string]string{"play_pause": "16", "next": "17", "prev": "18"}[action]; ok {
		_, err := jxa(pressMediaKey, key)
		return err
	}
	st, err := a.Status()
	if err != nil {
		return err
	}
	switch action {
	case "stop": // there is no stop key on a Mac
		if !st.IsPlayingAudio {
			return nil
		}
		return a.MediaKey("play_pause")
	case "mute":
		return a.SetMuted(!st.Muted)
	case "vol_up":
		return a.SetVolume(st.VolumePercent + 6)
	case "vol_down":
		return a.SetVolume(st.VolumePercent - 6)
	}
	return fmt.Errorf("unknown media action %q", action)
}

type macDesktop struct{}

const listWindows = `function run() {
  const out = [];
  for (const p of Application('System Events').processes.whose({ backgroundOnly: false })()) {
    try {
      const front = p.frontmost(), pid = p.unixId(), app = p.name();
      p.windows.name().forEach((t, i) => out.push({ handle: i, pid: pid, title: t ? t + ' - ' + app : app, active: front && i === 0 }));
    } catch (e) {}
  }
  return JSON.stringify(out);
}`

// onWindow gets the process, the window's place in it, and what to do.
const onWindow = `function run(argv) {
  const p = Application('System Events').processes.whose({ unixId: Number(argv[0]) })()[0];
  const w = p.windows[Number(argv[1])];
  if (argv[2] === 'close') { w.buttons.whose({ subrole: 'AXCloseButton' })()[0].click(); return; }
  p.frontmost = true;
  w.actions.byName('AXRaise').perform();
}`

func (macDesktop) ListWindows() ([]WindowInfo, error) {
	out, err := jxa(listWindows)
	if err != nil {
		return nil, err
	}
	return parseMacWindows(out)
}

func (d macDesktop) do(find func([]WindowInfo, string) (WindowInfo, error), query, what string) (WindowInfo, error) {
	list, err := d.ListWindows()
	if err != nil {
		return WindowInfo{}, err
	}
	w, err := find(list, query)
	if err != nil {
		return w, err
	}
	_, err = jxa(onWindow, strconv.Itoa(w.PID), strconv.Itoa(int(w.Handle)), what)
	return w, err
}

func (d macDesktop) FocusWindow(q string) (WindowInfo, error) {
	w, err := d.do(findWindow, q, "focus")
	w.Active = err == nil
	return w, err
}
func (d macDesktop) CloseWindow(q string) (WindowInfo, error) {
	return d.do(windowToClose, q, "close")
}

func (macDesktop) OpenTarget(target string) error {
	target, err := openable(target)
	if err != nil {
		return err
	}
	_, err = ask("", "open", target)
	return err
}

// Without a UTF-8 locale, as in a login service, these two garble anything but English.
func (macDesktop) GetClipboard() (string, error) {
	return ask("", "env", "LC_CTYPE=UTF-8", "pbpaste")
}

func (macDesktop) SetClipboard(text string) error {
	_, err := ask(text, "env", "LC_CTYPE=UTF-8", "pbcopy")
	return err
}

func (macDesktop) CaptureScreenPNG(out string) (string, error) {
	path, err := shotPath(out)
	if err != nil {
		return "", err
	}
	if _, err := ask("", "screencapture", "-x", "-t", "png", path); err != nil {
		return "", err
	}
	return tookShot(path)
}

func (macDesktop) IdleFor() (time.Duration, error) {
	out, err := ask("", "ioreg", "-r", "-d", "1", "-c", "IOHIDSystem")
	if err != nil {
		return 0, err
	}
	return parseHIDIdle(out)
}
