package desk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/letters"
)

// The macOS and Linux drivers run the system's own programs. Running them and
// reading their answers lives here, without a build tag, so every system tests it.

const commandLimit = 10 * time.Second

// ask runs a program with in on its input and returns what it printed.
func ask(in, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), commandLimit)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = time.Second
	cmd.Stdin = strings.NewReader(in)
	var out, bad bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &bad
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("%s did not answer in %s", name, commandLimit)
		}
		if why := strings.TrimSpace(bad.String()); why != "" {
			return "", fmt.Errorf("%s: %s", name, why)
		}
		return "", fmt.Errorf("%s: %w", name, err)
	}
	return out.String(), nil
}

// firstInstalled picks the first program that exists, or names what to install.
func firstInstalled(what string, names ...string) (string, error) {
	for _, n := range names {
		if _, err := exec.LookPath(n); err == nil {
			return n, nil
		}
	}
	return "", fmt.Errorf("%s needs one of these installed: %s", what, strings.Join(names, ", "))
}

func findWindow(list []WindowInfo, query string) (WindowInfo, error) {
	q := letters.Lower(strings.TrimSpace(query))
	if q == "" {
		return WindowInfo{}, errors.New("window title query is required")
	}
	found := matching(list, q)
	if len(found) == 0 {
		return WindowInfo{}, fmt.Errorf("no open window matching %q", query)
	}
	return found[0], nil
}

// windowToClose is findWindow for an act that cannot be undone: when several
// windows fit, it names them instead of picking one.
func windowToClose(list []WindowInfo, query string) (WindowInfo, error) {
	w, err := findWindow(list, query)
	if err != nil {
		return w, err
	}
	q := letters.Lower(strings.TrimSpace(query))
	found := matching(list, q)
	if len(found) == 1 || letters.Lower(strings.TrimSpace(w.Title)) == q && !sameTitle(found[0], found[1]) {
		return w, nil
	}
	var titles []string
	for _, f := range found[:min(len(found), 6)] {
		titles = append(titles, strconv.Quote(f.Title))
	}
	return WindowInfo{}, fmt.Errorf("nothing was closed: %d windows match %q (%s); say which one by its full title", len(found), query, strings.Join(titles, ", "))
}

func sameTitle(a, b WindowInfo) bool {
	return letters.Lower(strings.TrimSpace(a.Title)) == letters.Lower(strings.TrimSpace(b.Title))
}

// matching lists the windows with q in the title, those called exactly q first.
func matching(list []WindowInfo, q string) []WindowInfo {
	var exact, rest []WindowInfo
	for _, w := range list {
		switch title := letters.Lower(strings.TrimSpace(w.Title)); {
		case title == q:
			exact = append(exact, w)
		case strings.Contains(title, q):
			rest = append(rest, w)
		}
	}
	return append(exact, rest...)
}

// openable refuses what the opener would read as an option.
func openable(target string) (string, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return "", errors.New("empty target")
	}
	if strings.HasPrefix(target, "-") {
		return "", fmt.Errorf("cannot open %q", target)
	}
	return target, nil
}

// shotPath is where a screenshot goes when the caller does not say.
func shotPath(out string) (string, error) {
	if out != "" {
		return out, os.MkdirAll(filepath.Dir(out), 0o755)
	}
	// A picture of the screen is private: earlier ones do not stay around.
	const mine = "axon-screen-*.png"
	old, _ := filepath.Glob(filepath.Join(os.TempDir(), mine))
	for _, p := range old {
		if fi, err := os.Stat(p); err == nil && time.Since(fi.ModTime()) > time.Hour {
			_ = os.Remove(p)
		}
	}
	f, err := os.CreateTemp("", mine)
	if err != nil {
		return "", err
	}
	return f.Name(), f.Close()
}

// tookShot checks that a picture was really written.
func tookShot(path string) (string, error) {
	if fi, err := os.Stat(path); err != nil || fi.Size() < 100 {
		return "", errors.New("the screen could not be captured: is the screen on, and is Axon allowed to record it?")
	}
	return path, nil
}

var percent = regexp.MustCompile(`(\d+)%`)

func parsePercent(s string) (int, error) {
	m := percent.FindStringSubmatch(s)
	if m == nil {
		return 0, fmt.Errorf("no volume in %q", strings.TrimSpace(s))
	}
	return strconv.Atoi(m[1])
}

// parseMacVolume reads "50 false". A device without its own volume says "missing value".
func parseMacVolume(s string) (AudioStatus, error) {
	vol, muted, _ := strings.Cut(strings.TrimSpace(s), ",")
	n, err := strconv.Atoi(strings.TrimSpace(vol))
	if err != nil {
		return AudioStatus{}, errors.New("this sound output has no volume of its own")
	}
	return AudioStatus{VolumePercent: n, Muted: strings.TrimSpace(muted) == "true"}, nil
}

// parseWmctrl reads `wmctrl -lp`: id, desktop, pid, host, title.
func parseWmctrl(s string, active uint64) []WindowInfo {
	var list []WindowInfo
	for _, line := range strings.Split(s, "\n") {
		f := strings.Fields(line)
		if len(f) < 5 {
			continue
		}
		id, err := strconv.ParseUint(f[0], 0, 64)
		if err != nil {
			continue
		}
		pid, _ := strconv.Atoi(f[2])
		title := line
		for range 4 { // drop the first four columns, keep the title as it is
			title = strings.TrimLeft(title, " ")
			title = title[strings.IndexByte(title, ' '):]
		}
		list = append(list, WindowInfo{Handle: uintptr(id), PID: pid, Title: strings.TrimSpace(title), Active: id == active})
	}
	return list
}

func parseMacWindows(s string) ([]WindowInfo, error) {
	var list []WindowInfo
	if err := json.Unmarshal([]byte(s), &list); err != nil {
		return nil, fmt.Errorf("window list: %w", err)
	}
	return list, nil
}

var hidIdle = regexp.MustCompile(`"HIDIdleTime" = (\d+)`)

// parseHIDIdle reads the idle nanoseconds out of `ioreg -c IOHIDSystem`.
func parseHIDIdle(s string) (time.Duration, error) {
	m := hidIdle.FindStringSubmatch(s)
	if m == nil {
		return 0, errors.New("ioreg gave no idle time")
	}
	n, err := strconv.ParseInt(m[1], 10, 64)
	return time.Duration(n), err
}
