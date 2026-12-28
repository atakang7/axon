package axon

import (
	"context"
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/tools"
)

// Every default tool, one micro call each, real implementations, timed.
// A tool call that is slow or broken compounds over a whole run.
func TestEveryDefaultToolWorksFast(t *testing.T) {
	sess := newTestSession(t)
	dir := t.TempDir()
	sess.Cwd = dir
	shells := tools.NewBackgroundShellsAt(filepath.Join(t.TempDir(), "bg"))
	tools := map[string]Tool{}
	for _, tl := range builtinTools(sess, shells, DefaultLimits(), nil) {
		tools[tl.Name] = tl
	}
	call := func(name, args, want string, max time.Duration) string {
		t.Helper()
		tl, ok := tools[name]
		if !ok {
			t.Fatalf("%s missing from default tools", name)
		}
		s := time.Now()
		out, err := tl.Fn(context.Background(), json.RawMessage(args))
		d := time.Since(s)
		t.Logf("%-12s %6.2fs err=%v out=%.120q", name, d.Seconds(), err, out)
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if !strings.Contains(out, want) {
			t.Errorf("%s: want %q in %q", name, want, out)
		}
		if d > max {
			t.Errorf("%s took %v (max %v)", name, d, max)
		}
		return out
	}
	sec := time.Second
	call("write_file", `{"path":"a.html","content":"<h1>hello axon</h1>\n"}`, "", sec)
	call("read_file", `{"path":"a.html"}`, "hello axon", sec)
	call("edit", `{"path":"a.html","old_string":"hello","new_string":"bye"}`, "", sec)
	call("read_file", `{"path":"a.html"}`, "bye axon", sec)
	call("grep", `{"pattern":"bye"}`, "a.html", 3*sec)
	call("glob", `{"pattern":"*.html"}`, "a.html", sec)
	call("bash", `{"command":"echo hi-from-bash"}`, "hi-from-bash", 5*sec)
	bg := call("bash", `{"command":"echo started; sleep 30","run_in_background":true}`, "", 3*sec)
	m := regexp.MustCompile(`shell_id:\s*(\S+)`).FindStringSubmatch(bg)
	if m == nil {
		t.Fatalf("no shell id in %q", bg)
	}
	id := m[1]
	deadline := time.Now().Add(3 * time.Second)
	var bgOut string
	for {
		bgOut = call("bash_output", `{"shell_id":"`+id+`","until":"started"}`, "", sec)
		if strings.Contains(bgOut, "started") || time.Now().After(deadline) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !strings.Contains(bgOut, "started") {
		t.Errorf("bash_output: want %q in %q", "started", bgOut)
	}
	call("kill_shell", `{"shell_id":"`+id+`"}`, "", 3*sec)
	call("screenshot", `{"target":"a.html","wait_ms":100}`, "desktop.png", 60*sec) // the first Chrome of a machine
	call("screenshot", `{"target":"a.html","wait_ms":100}`, "desktop.png", 10*sec)
}
