package desk

import (
	"context"
	"strings"
	"time"
)

// This file looks whether something really happened on the desktop. That a
// command gave no error says only that it was asked for.

var (
	closesFor = 1500 * time.Millisecond
	opensFor  = 3 * time.Second
	lookAgain = 100 * time.Millisecond
)

// until asks ok again and again, for at most d.
func until(ctx context.Context, d time.Duration, ok func() bool) bool {
	for end := time.Now().Add(d); ; {
		if ok() {
			return true
		}
		if time.Now().After(end) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(lookAgain):
		}
	}
}

// stillOpen reports a window that was asked to close and did not. When the
// windows cannot be listed nothing is known, and that is not "still open".
func (ts *Toolset) stillOpen(ctx context.Context, w WindowInfo) bool {
	return !until(ctx, closesFor, func() bool {
		list, err := ts.Desktop.ListWindows()
		if err != nil {
			return true
		}
		for _, x := range list {
			if same(x, w) {
				return false
			}
		}
		return true
	})
}

// newInFront waits for what opening something brings: a window that was not
// there, one that came to the front, or one with a new title (a browser's new
// tab).
func (ts *Toolset) newInFront(ctx context.Context, before []WindowInfo, err error) (got WindowInfo, ok bool) {
	if err != nil {
		return got, false
	}
	ok = until(ctx, opensFor, func() bool {
		now, err := ts.Desktop.ListWindows()
		if err != nil {
			return false
		}
		for _, w := range now {
			known := false
			for _, b := range before {
				if same(w, b) {
					known = w.Title == b.Title && (b.Active || !w.Active)
					break
				}
			}
			if !known {
				got = w
				return true
			}
		}
		return false
	})
	return got, ok
}

// same reports one window seen twice. Not every system gives windows a handle.
func same(a, b WindowInfo) bool {
	if a.Handle != 0 || b.Handle != 0 {
		return a.Handle == b.Handle
	}
	return a.PID == b.PID && a.Title == b.Title
}

// plainLines is text without the line ends each system writes its own way.
func plainLines(s string) string {
	return strings.TrimRight(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
}

// InFront is the title of the window the user has in front of them. It is ""
// when that is unknown or when they asked their browser for privacy.
func InFront(d DesktopController) string {
	if d == nil {
		return ""
	}
	list, err := d.ListWindows()
	if err != nil {
		return ""
	}
	for _, w := range list {
		if !w.Active {
			continue
		}
		low := strings.ToLower(w.Title)
		for _, private := range []string{"incognito", "inprivate", "private browsing", "gizli"} {
			if strings.Contains(low, private) {
				return ""
			}
		}
		title := []rune(strings.TrimSpace(w.Title))
		if len(title) > 200 {
			title = title[:200]
		}
		return string(title)
	}
	return ""
}
