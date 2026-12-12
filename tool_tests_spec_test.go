package axon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// TestToolTestsSpec verifies every Go tool behavior listed in TOOL_TESTS.md and logs timing.
func TestToolTestsSpec(t *testing.T) {
	t.Run("read_file", func(t *testing.T) {
		s, dir := stdSession(t)
		read := ReadFileTool(s, DefaultLimits())

		// huge file -> max 100 KB, footer says where to read on
		var big strings.Builder
		for i := 0; i < 4000; i++ {
			fmt.Fprintf(&big, "line-%04d %s\n", i+1, strings.Repeat("a", 80))
		}
		if err := os.WriteFile(filepath.Join(dir, "huge.txt"), []byte(big.String()), 0644); err != nil {
			t.Fatal(err)
		}
		t0 := time.Now()
		out, err := read.Fn(context.Background(), mustJSON(t, map[string]any{"path": "huge.txt", "limit": 5000}))
		t.Logf("read_file huge: %v (%d bytes)", time.Since(t0), len(out))
		if err != nil {
			t.Fatalf("huge file: %v", err)
		}
		if len(out) > readFileMaxBytes+1024 {
			t.Fatalf("huge file exceeded ~100KB cap: %d bytes", len(out))
		}
		if !strings.Contains(out, "read on with offset") {
			t.Fatalf("huge file missing footer: %q", out[max(0, len(out)-160):])
		}

		// offset past end -> "past the end" message
		if err := os.WriteFile(filepath.Join(dir, "small.txt"), []byte("a\nb\n"), 0644); err != nil {
			t.Fatal(err)
		}
		out, err = read.Fn(context.Background(), mustJSON(t, map[string]any{"path": "small.txt", "offset": 99}))
		if err != nil || !strings.Contains(out, "past the end") {
			t.Fatalf("offset past end: out=%q err=%v", out, err)
		}

		// empty file -> [empty file]
		if err := os.WriteFile(filepath.Join(dir, "empty.txt"), nil, 0644); err != nil {
			t.Fatal(err)
		}
		out, err = read.Fn(context.Background(), mustJSON(t, map[string]any{"path": "empty.txt"}))
		if err != nil || out != "[empty file]" {
			t.Fatalf("empty file: out=%q err=%v", out, err)
		}
	})

	t.Run("edit", func(t *testing.T) {
		s, dir := stdSession(t)
		read, edit := ReadFileTool(s, DefaultLimits()), EditTool(s)

		// not read first -> refused
		p := filepath.Join(dir, "e.txt")
		os.WriteFile(p, []byte("alpha\nbeta\n"), 0644)
		if _, err := edit.Fn(context.Background(), mustJSON(t, map[string]any{"path": "e.txt", "old_string": "alpha", "new_string": "ALPHA"})); err == nil {
			t.Fatal("expected refusal when not read first")
		}

		// read, then changed externally -> refused
		if _, err := read.Fn(context.Background(), mustJSON(t, map[string]any{"path": "e.txt"})); err != nil {
			t.Fatal(err)
		}
		time.Sleep(15 * time.Millisecond)
		os.WriteFile(p, []byte("alpha\nbeta\ngamma\n"), 0644)
		if _, err := edit.Fn(context.Background(), mustJSON(t, map[string]any{"path": "e.txt", "old_string": "alpha", "new_string": "ALPHA"})); err == nil || !strings.Contains(err.Error(), "changed since") {
			t.Fatalf("expected changed-since refusal, got %v", err)
		}

		// old string appears twice -> refused, says how many
		os.WriteFile(filepath.Join(dir, "dup.txt"), []byte("foo\nbar\nfoo\n"), 0644)
		read.Fn(context.Background(), mustJSON(t, map[string]any{"path": "dup.txt"}))
		if _, err := edit.Fn(context.Background(), mustJSON(t, map[string]any{"path": "dup.txt", "old_string": "foo", "new_string": "baz"})); err == nil || !strings.Contains(err.Error(), "2 times") {
			t.Fatalf("expected 2 times refusal, got %v", err)
		}

		// old string missing, only whitespace differs -> names the line, shows real text
		os.WriteFile(filepath.Join(dir, "ws.txt"), []byte("line1\n\tindented_value\nline3\n"), 0644)
		read.Fn(context.Background(), mustJSON(t, map[string]any{"path": "ws.txt"}))
		if _, err := edit.Fn(context.Background(), mustJSON(t, map[string]any{"path": "ws.txt", "old_string": "    indented_value", "new_string": "x"})); err == nil || !strings.Contains(err.Error(), "line 2") || !strings.Contains(err.Error(), `\tindented_value`) {
			t.Fatalf("expected whitespace hint with line 2 and real text, got %v", err)
		}

		// CRLF file -> stays CRLF
		os.WriteFile(filepath.Join(dir, "crlf.txt"), []byte("one\r\ntwo\r\nthree\r\n"), 0644)
		read.Fn(context.Background(), mustJSON(t, map[string]any{"path": "crlf.txt"}))
		if _, err := edit.Fn(context.Background(), mustJSON(t, map[string]any{"path": "crlf.txt", "old_string": "two", "new_string": "TWO"})); err != nil {
			t.Fatalf("crlf edit: %v", err)
		}
		got, _ := os.ReadFile(filepath.Join(dir, "crlf.txt"))
		if string(got) != "one\r\nTWO\r\nthree\r\n" {
			t.Fatalf("crlf lost: %q", string(got))
		}
	})

	t.Run("write_file", func(t *testing.T) {
		s, dir := stdSession(t)
		w := WriteFileTool(s)

		// unread existing file -> refused
		os.WriteFile(filepath.Join(dir, "existing.txt"), []byte("hi"), 0644)
		if _, err := w.Fn(context.Background(), mustJSON(t, map[string]any{"path": "existing.txt", "content": "bye"})); err == nil {
			t.Fatal("expected refusal for unread existing file")
		}

		// path is a folder -> refused
		os.MkdirAll(filepath.Join(dir, "sub"), 0755)
		if _, err := w.Fn(context.Background(), mustJSON(t, map[string]any{"path": "sub", "content": "bye"})); err == nil || !strings.Contains(err.Error(), "directory") {
			t.Fatalf("expected directory refusal, got %v", err)
		}
	})

	t.Run("bash", func(t *testing.T) {
		s, dir := stdSession(t)
		shells := NewBackgroundShellsAt(filepath.Join(t.TempDir(), "bg"))
		bash := BashTool(s, shells, DefaultLimits())

		// 2M lines + error at end -> tail shown + error line shown
		t0 := time.Now()
		out, err := bash.Fn(context.Background(), mustJSON(t, map[string]any{
			"command": `node -e "const chunk = 'ok line\n'.repeat(10000); for (let i = 0; i < 200; i++) process.stdout.write(chunk); console.log('ERROR: final boom'); for (let i = 0; i < 100; i++) console.log('tail-' + i);"`,
			"timeout": 20,
		}))
		t.Logf("bash 2M lines: %v (out=%d bytes)", time.Since(t0), len(out))
		if err != nil {
			t.Fatalf("2M lines: %v", err)
		}
		if !strings.Contains(out, "ERROR: final boom") || !strings.Contains(out, "tail-99") {
			t.Fatalf("2M lines missing error or tail: %q", out)
		}

		// sleep 300 & -> returns within 3s
		t0 = time.Now()
		out, err = bash.Fn(context.Background(), mustJSON(t, map[string]any{"command": "sleep 300 &"}))
		d := time.Since(t0)
		t.Logf("bash sleep 300 &: %v out=%q", d, out)
		if err != nil {
			t.Fatalf("sleep 300 &: %v", err)
		}
		if d > 3500*time.Millisecond {
			t.Fatalf("sleep 300 & took %v (>3.5s)", d)
		}

		// binary output -> [binary output ...], not garbage
		out, err = bash.Fn(context.Background(), mustJSON(t, map[string]any{"command": `node -e "process.stdout.write(Buffer.from([0,1,2,3,4,5,6,7,8,9,0,0,0,0,255,254]))"`}))
		if err != nil || !strings.Contains(out, "[binary output") {
			t.Fatalf("binary output: out=%q err=%v", out, err)
		}

		// read x -> no hang
		t0 = time.Now()
		out, err = bash.Fn(context.Background(), mustJSON(t, map[string]any{"command": "read x; echo done", "timeout": 5}))
		t.Logf("bash read x: %v", time.Since(t0))
		if err != nil || time.Since(t0) > 3*time.Second {
			t.Fatalf("read x hung or failed: d=%v err=%v out=%q", time.Since(t0), err, out)
		}

		// cd / export -> kept in next call
		os.MkdirAll(filepath.Join(dir, "sub1"), 0755)
		_, err = bash.Fn(context.Background(), mustJSON(t, map[string]any{"command": "cd sub1 && export AXON_TEST_VAR=hello123"}))
		if err != nil {
			t.Fatalf("cd/export: %v", err)
		}
		out, err = bash.Fn(context.Background(), mustJSON(t, map[string]any{"command": "pwd && echo $AXON_TEST_VAR"}))
		if err != nil || !strings.Contains(out, "sub1") || !strings.Contains(out, "hello123") {
			t.Fatalf("cd/export not kept: out=%q err=%v", out, err)
		}

		// over timeout -> killed, says timeout
		t0 = time.Now()
		out, err = bash.Fn(context.Background(), mustJSON(t, map[string]any{"command": "sleep 10", "timeout": 1}))
		t.Logf("bash timeout: %v out=%q", time.Since(t0), out)
		if err != nil || !strings.Contains(strings.ToLower(out), "timed out") {
			t.Fatalf("expected timed out, got out=%q err=%v", out, err)
		}
	})

	t.Run("bash_output_and_kill_shell", func(t *testing.T) {
		s, _ := stdSession(t)
		shells := NewBackgroundShellsAt(filepath.Join(t.TempDir(), "bg"))
		defer shells.KillAll()
		bash := BashTool(s, shells, DefaultLimits())
		outTool := BashOutputTool(shells, DefaultLimits())
		killTool := KillShellTool(shells, DefaultLimits())

		bg, err := bash.Fn(context.Background(), mustJSON(t, map[string]any{
			"command":           `for i in 1 2 3 4 5 6 7 8 9 10; do echo tick-$i; sleep 0.15; done`,
			"run_in_background": true,
		}))
		if err != nil {
			t.Fatal(err)
		}
		m := regexp.MustCompile(`shell_id:\s*(\S+)`).FindStringSubmatch(bg)
		if m == nil {
			t.Fatalf("no shell_id in %q", bg)
		}
		id := m[1]
		var r1 string
		for i := 0; i < 20; i++ {
			time.Sleep(150 * time.Millisecond)
			r1, err = outTool.Fn(context.Background(), mustJSON(t, map[string]any{"shell_id": id, "wait_seconds": 0}))
			if err != nil {
				t.Fatalf("first read: %v", err)
			}
			if strings.Contains(r1, "tick-") {
				break
			}
		}
		if !strings.Contains(r1, "tick-") {
			t.Fatalf("first read never saw output: %q", r1)
		}
		time.Sleep(400 * time.Millisecond)
		r2, err := outTool.Fn(context.Background(), mustJSON(t, map[string]any{"shell_id": id, "wait_seconds": 0}))
		if err != nil || !strings.Contains(r2, "tick-") || r2 == r1 {
			t.Fatalf("second read expected new lines: r1=%q r2=%q err=%v", r1, r2, err)
		}

		// kill -> stops
		if _, err := killTool.Fn(context.Background(), mustJSON(t, map[string]any{"shell_id": id, "wait_seconds": 0})); err != nil {
			t.Fatalf("kill live: %v", err)
		}
		// unknown id -> error
		if _, err := killTool.Fn(context.Background(), mustJSON(t, map[string]any{"shell_id": "nonexistent-id"})); err == nil {
			t.Fatal("expected error for unknown shell_id")
		}
	})

	t.Run("grep", func(t *testing.T) {
		s, dir := stdSession(t)
		grep := GrepTool(s, DefaultLimits())

		// bad regex -> error
		if _, err := grep.Fn(context.Background(), mustJSON(t, map[string]any{"pattern": "[unclosed"})); err == nil {
			t.Fatal("expected error for bad regex")
		}

		// missing path -> error
		if _, err := grep.Fn(context.Background(), mustJSON(t, map[string]any{"pattern": "foo", "path": "does-not-exist"})); err == nil {
			t.Fatal("expected error for missing path")
		}

		// per-file cap hit -> says more matches exist
		var lines strings.Builder
		for i := 0; i < 300; i++ {
			fmt.Fprintf(&lines, "needle-%d\n", i)
		}
		os.WriteFile(filepath.Join(dir, "many.txt"), []byte(lines.String()), 0644)
		out, err := grep.Fn(context.Background(), mustJSON(t, map[string]any{"pattern": "needle-"}))
		if err != nil {
			t.Fatalf("grep cap: %v", err)
		}
		if !strings.Contains(strings.ToLower(out), "more") {
			t.Fatalf("expected 'more' notice when per-file cap hit, got:\n%s", out)
		}
	})

	t.Run("glob", func(t *testing.T) {
		s, dir := stdSession(t)
		os.MkdirAll(filepath.Join(dir, ".git", "objects"), 0755)
		os.WriteFile(filepath.Join(dir, ".git", "config"), []byte("x"), 0644)
		os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a"), 0644)
		glob := GlobTool(s)

		// no match -> says so
		out, err := glob.Fn(context.Background(), mustJSON(t, map[string]any{"pattern": "*.rs"}))
		if err != nil || !strings.Contains(out, "no files match") {
			t.Fatalf("glob no match: out=%q err=%v", out, err)
		}

		// never lists .git
		out, err = glob.Fn(context.Background(), mustJSON(t, map[string]any{"pattern": "**/*"}))
		if err != nil || strings.Contains(out, ".git") {
			t.Fatalf("glob listed .git: out=%q err=%v", out, err)
		}
	})

	t.Run("todo_write", func(t *testing.T) {
		s, _ := stdSession(t)
		todo := TodoTool(s)

		// two in_progress -> refused
		if _, err := todo.Fn(context.Background(), mustJSON(t, map[string]any{
			"todos": []map[string]string{
				{"content": "one", "status": "in_progress"},
				{"content": "two", "status": "in_progress"},
			},
		})); err == nil {
			t.Fatal("expected refusal for two in_progress")
		}

		// empty content -> refused with item number
		if _, err := todo.Fn(context.Background(), mustJSON(t, map[string]any{
			"todos": []map[string]string{
				{"content": "one", "status": "pending"},
				{"content": "   ", "status": "pending"},
			},
		})); err == nil || !strings.Contains(err.Error(), "2") {
			t.Fatalf("expected refusal naming item 2, got %v", err)
		}
	})

	t.Run("view_image", func(t *testing.T) {
		s, dir := stdSession(t)
		vi := ViewImageTool(s)

		// non-image renamed .png -> refused
		os.WriteFile(filepath.Join(dir, "fake.png"), []byte("not a png at all"), 0644)
		if _, err := vi.Fn(context.Background(), mustJSON(t, map[string]any{"path": "fake.png"})); err == nil {
			t.Fatal("expected refusal for fake.png")
		}

		// missing / folder -> refused
		if _, err := vi.Fn(context.Background(), mustJSON(t, map[string]any{"path": "missing.png"})); err == nil {
			t.Fatal("expected refusal for missing file")
		}
		os.MkdirAll(filepath.Join(dir, "imgdir"), 0755)
		if _, err := vi.Fn(context.Background(), mustJSON(t, map[string]any{"path": "imgdir"})); err == nil {
			t.Fatal("expected refusal for folder")
		}
	})

	t.Run("screenshot", func(t *testing.T) {
		dir := t.TempDir()
		shot := ScreenshotTool(dirWS(dir))

		// bad viewport -> error
		os.WriteFile(filepath.Join(dir, "ok.html"), []byte("<h1>ok</h1>"), 0644)
		if _, err := shot.Fn(context.Background(), mustJSON(t, map[string]any{"target": "ok.html", "viewports": "badviewport"})); err == nil {
			t.Fatal("expected error for bad viewport")
		}

		// page throws -> exception in result
		os.WriteFile(filepath.Join(dir, "throw.html"), []byte(`<script>throw new Error("kaboom")</script>`), 0644)
		t0 := time.Now()
		out, err := shot.Fn(context.Background(), mustJSON(t, map[string]any{"target": "throw.html", "wait_ms": 100}))
		t.Logf("screenshot throw: %v out=%s", time.Since(t0), out)
		if err != nil || !strings.Contains(out, "kaboom") {
			t.Fatalf("expected exception in result, got out=%q err=%v", out, err)
		}
	})

	t.Run("memory_search", func(t *testing.T) {
		stop := make(chan struct{})
		dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-stop:
			case <-time.After(30 * time.Second):
			case <-r.Context().Done():
			}
		}))
		defer func() {
			close(stop)
			dead.Close()
		}()
		// Add record with nil embedder first so Add does not block on dead embedder, then reopen with dead embedder.
		memPath := filepath.Join(t.TempDir(), "mem.jsonl")
		seed, err := OpenMemory(memPath, nil)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = seed.Add(context.Background(), MemoryRecord{
			Kind: "rule", Key: "speed", Text: "Always keep browser tools blazingly fast",
		})
		store, err := OpenMemory(memPath, &Embedder{
			BaseURL: dead.URL,
			APIKey:  "test",
			Model:   "test",
			Dims:    4,
			http:    &http.Client{Timeout: 20 * time.Second},
		})
		if err != nil {
			t.Fatal(err)
		}
		ms := MemorySearchTool(store, "axon")

		// empty query -> error
		if _, err := ms.Fn(context.Background(), mustJSON(t, map[string]any{"query": "   "})); err == nil {
			t.Fatal("expected error for empty query")
		}

		// embed endpoint dead -> keyword results within ~10s
		t0 := time.Now()
		out, err := ms.Fn(context.Background(), mustJSON(t, map[string]any{"query": "browser tools fast"}))
		d := time.Since(t0)
		t.Logf("memory_search dead embed: %v out=%q", d, out)
		if err != nil {
			t.Fatalf("memory_search dead embed: %v", err)
		}
		if d > 12*time.Second {
			t.Fatalf("memory_search dead embed took %v (>12s)", d)
		}
		if !strings.Contains(out, "blazingly fast") {
			t.Fatalf("expected keyword fallback hit, got %q", out)
		}
	})

	t.Run("browser_guard", func(t *testing.T) {
		a := &Agent{}
		a.noteBrowserURL("new_page", json.RawMessage(`{"url":"https://example.com/dashboard"}`))
		msg := a.browserShellBlock("bash", json.RawMessage(`{"command":"curl -s https://example.com/api"}`))
		if msg == "" || !strings.Contains(msg, "refused") {
			t.Fatalf("expected browser guard refusal, got %q", msg)
		}
		// Different host is allowed
		if ok := a.browserShellBlock("bash", json.RawMessage(`{"command":"curl -s https://other.org/api"}`)); ok != "" {
			t.Fatalf("unexpected refusal for other host: %q", ok)
		}
	})
}
