package fleet

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Only what a closed window left behind is told, once, and it is kept until
// the user heard it.
func TestWhatAClosedWindowLeftIsToldOnce(t *testing.T) {
	dir := t.TempDir()
	put := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	put("1.json", `{"pid":1}`)
	open := put("1.said-5.json", `{"text":"still coming"}`)
	put("3.json", `{"pid":3}`) // it crashed
	crashed := put("3.in.json", `{"text":"run\nthe tests","cwd":"/code/shop"}`)
	old := put("2.said-5.json", `{"text":"last week"}`)
	if err := os.Chtimes(old, time.Now(), time.Now().Add(-48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	put("prefs.old.json", `{"text":"not a message"}`)

	sb := NewSessionBridge(dir, nil)
	sb.Alive = func(pid int) bool { return pid != 3 }
	type news struct {
		line string
		told func()
	}
	got := make(chan news, 99)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go sb.NotBegun(ctx, 10*time.Millisecond, func(line string, told func()) { got <- news{line, told} })

	n := <-got
	if !strings.Contains(n.line, "The window in shop closed before it got to “run the tests”") {
		t.Errorf("told %q", n.line)
	}
	if _, err := os.Stat(crashed); err != nil {
		t.Error("it was dropped before the user heard it")
	}
	select {
	case n := <-got:
		t.Errorf("also told %q", n.line)
	case <-time.After(200 * time.Millisecond):
	}
	n.told()
	for _, gone := range []string{crashed, old} {
		if _, err := os.Stat(gone); err == nil {
			t.Errorf("%s was left behind", filepath.Base(gone))
		}
	}
	if _, err := os.Stat(open); err != nil {
		t.Error("the message of an open window was taken")
	}
}
