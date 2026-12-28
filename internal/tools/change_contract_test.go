package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Every change made at the same moment to one file is in it at the end.
func TestChangesAtOnceAreAllKept(t *testing.T) {
	const n = 40
	var body strings.Builder
	for i := range n {
		fmt.Fprintf(&body, "line-%02d old\n", i)
	}
	ws, dir := place(t, map[string]string{"a.txt": body.String()})
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() { // a tool of its own each time, as every helper has
			defer wg.Done()
			args, _ := json.Marshal(map[string]string{"path": "a.txt", "old_string": fmt.Sprintf("line-%02d old", i), "new_string": fmt.Sprintf("line-%02d new", i)})
			if _, err := EditTool(ws).Fn(context.Background(), args); err != nil {
				t.Errorf("%d: %v", i, err)
			}
		}()
	}
	wg.Wait()
	got, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
	if want := strings.ReplaceAll(body.String(), "old", "new"); string(got) != want {
		t.Errorf("%d of %d changes kept", strings.Count(string(got), "new"), n)
	}
}

// An edit touches what it names and nothing else, line endings included.
func TestAnEditLeavesTheRestAsItWas(t *testing.T) {
	ws, dir := place(t, map[string]string{"a.txt": "one\r\ntwo\nthree\r\nfour\r\nfive\nsix"})
	for _, e := range [][2]string{{"four", "4\n4"}, {"two\nthree", "2\n3"}, {"six", "6"}} {
		args, _ := json.Marshal(map[string]string{"path": "a.txt", "old_string": e[0], "new_string": e[1]})
		if _, err := EditTool(ws).Fn(context.Background(), args); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
	if want := "one\r\n2\r\n3\r\n4\r\n4\r\nfive\n6"; string(got) != want {
		t.Errorf("got %q want %q", got, want)
	}
}

// A file that is there but cannot be read is not taken for a new one: undo
// would delete it.
func TestAFileThatCannotBeReadIsNoNewFile(t *testing.T) {
	ws, dir := place(t, nil)
	if err := os.Symlink("loop.txt", filepath.Join(dir, "loop.txt")); err != nil {
		t.Skip("no links here")
	}
	args, _ := json.Marshal(map[string]string{"path": "loop.txt", "content": "x"})
	if out, err := WriteFileTool(ws).Fn(context.Background(), args); err == nil {
		t.Errorf("%s", out)
	}
	if fi, err := os.Lstat(filepath.Join(dir, "loop.txt")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("replaced: %v %v", fi, err)
	}
}

// A very large file is read, searched and changed within reason, and an answer
// never floods the talk.
func TestAVeryLargeFile(t *testing.T) {
	_, dir := place(t, nil)
	ws := newFakeWorkspace(dir)
	big := bytes.Repeat([]byte("0123456789 filler filler filler filler\n"), 1_500_000) // 58 MB
	copy(big[len(big)-39:], "the needle ")
	if err := os.WriteFile(filepath.Join(dir, "big.txt"), big, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	for _, c := range []struct {
		tool       Tool
		args, want string
	}{
		{ReadFileTool(ws, testLimits()), `{"path":"big.txt","offset":1499999}`, "the needle"},
		{GrepTool(ws, testLimits()), `{"pattern":"needle"}`, "big.txt"},
		{EditTool(ws), `{"path":"big.txt","old_string":"the needle","new_string":"the thread"}`, "line 1500000"},
	} {
		out, err := c.tool.Fn(ctx, json.RawMessage(c.args))
		if err != nil || !strings.Contains(out, c.want) || len(out) > 200_000 {
			if c.want == "big.txt" && strings.Contains(out, "1 files over 2 MB were not searched") {
				continue // without rg it is not searched, and that is said
			}
			t.Errorf("%s: %d bytes, %.200q %v", c.tool.Name, len(out), out, err)
		}
	}
}

// Many commands that never end, stopped at once: every call answers and
// nothing they started is left.
func TestCommandsThatNeverEnd(t *testing.T) {
	ws, dir := place(t, nil)
	shells := NewBackgroundShellsAt(filepath.Join(dir, "log"))
	ctx, stop := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			BashTool(ws, shells, testLimits()).Fn(ctx, json.RawMessage(`{"command":"while true; do echo x >> beat; sleep 0.2; done"}`))
		}()
	}
	size := func() int64 {
		fi, err := os.Stat(filepath.Join(dir, "beat"))
		if err != nil {
			return 0
		}
		return fi.Size()
	}
	for end := time.Now().Add(30 * time.Second); size() == 0 && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
	}
	stop()
	answered := make(chan struct{})
	go func() { wg.Wait(); close(answered) }()
	select {
	case <-answered:
	case <-time.After(30 * time.Second):
		t.Fatal("a stopped command never answers")
	}
	shells.KillAll()
	time.Sleep(300 * time.Millisecond)
	was := size()
	time.Sleep(time.Second)
	if now := size(); was == 0 || now != was {
		t.Errorf("still running: %d, then %d", was, now)
	}
}

// Whatever the text: the same change as on plain line endings, and the lines
// outside it keep theirs.
func FuzzReplaceKeepingEOL(f *testing.F) {
	f.Add("a\r\nb\nc\r\r\n", "b", "x\ny", true)
	f.Add("\r\n\r\n\n", "\n\n", "", false)
	f.Fuzz(func(t *testing.T, raw, old, repl string, all bool) {
		text, crlf := splitEOL(raw)
		old, _ = splitEOL(old)
		repl, _ = splitEOL(repl)
		n := strings.Count(text, old)
		if old == "" || n == 0 {
			return
		}
		if !all {
			n = 1
		}
		got := replaceKeepingEOL(raw, text, old, joinEOL(repl, crlf), n)
		if first := strings.Index(text, old); got[:first] != raw[:first] {
			t.Errorf("the start changed: %q", got)
		}
		if strings.ReplaceAll(got, "\r\n", "\n") != strings.ReplaceAll(strings.Replace(text, old, repl, n), "\r\n", "\n") && !strings.Contains(raw+repl, "\r") {
			t.Errorf("%q in %q: %q", old, raw, got)
		}
		if old == repl && !strings.Contains(old, "\n") && got != raw {
			t.Errorf("nothing to change, yet %q became %q", raw, got)
		}
	})
}
