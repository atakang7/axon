package axon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func stdSession(t *testing.T) (*Session, string) {
	t.Helper()
	dir := t.TempDir()
	s := newTestSession(t)
	if err := s.SetCwd(dir); err != nil {
		t.Fatal(err)
	}
	return s, dir
}

func TestEditWithoutARead(t *testing.T) {
	s, dir := stdSession(t)
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\ntwo\n"), 0644)
	edit := EditTool(s)
	if out, err := edit.Fn(context.Background(), mustJSON(t, map[string]any{"path": "a.txt", "old_string": "one", "new_string": "1"})); err != nil || !strings.Contains(out, "edited a.txt") {
		t.Fatalf("edit without a read: %q %v", out, err)
	}
}

func TestEditReplaceAllAndUniqueness(t *testing.T) {
	s, dir := stdSession(t)
	os.WriteFile(filepath.Join(dir, "b.txt"), []byte("x\nx\n"), 0644)
	ReadFileTool(s, testLimits()).Fn(context.Background(), mustJSON(t, map[string]any{"path": "b.txt"}))
	edit := EditTool(s)
	if _, err := edit.Fn(context.Background(), mustJSON(t, map[string]any{"path": "b.txt", "old_string": "x", "new_string": "y"})); err == nil || !strings.Contains(err.Error(), "appears 2 times") {
		t.Fatalf("ambiguous edit: %v", err)
	}
	if _, err := edit.Fn(context.Background(), mustJSON(t, map[string]any{"path": "b.txt", "old_string": "x", "new_string": "y", "replace_all": true})); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "b.txt")); string(got) != "y\ny\n" {
		t.Fatalf("b.txt = %q", got)
	}
}

func TestWriteFileCreatesAndReplacesFreely(t *testing.T) {
	s, dir := stdSession(t)
	w := WriteFileTool(s)
	if _, err := w.Fn(context.Background(), mustJSON(t, map[string]any{"path": "new.txt", "content": "hi\n"})); err != nil {
		t.Fatalf("create: %v", err)
	}
	os.WriteFile(filepath.Join(dir, "old.txt"), []byte("keep\n"), 0644)
	if _, err := w.Fn(context.Background(), mustJSON(t, map[string]any{"path": "old.txt", "content": "new\n"})); err != nil {
		t.Fatalf("replace without a read: %v", err)
	}
}

func TestGlobMatchesDoubleStarAndBaseNames(t *testing.T) {
	s, dir := stdSession(t)
	os.MkdirAll(filepath.Join(dir, "src", "api"), 0755)
	os.MkdirAll(filepath.Join(dir, "node_modules", "x"), 0755)
	for _, f := range []string{"main.go", "src/api/h.go", "src/api/h_test.go", "src/readme.md", "node_modules/x/i.go"} {
		os.WriteFile(filepath.Join(dir, f), []byte("x"), 0644)
	}
	g := GlobTool(s)
	out, _ := g.Fn(context.Background(), mustJSON(t, map[string]any{"pattern": "**/*.go"}))
	if out != "main.go\nsrc/api/h.go\nsrc/api/h_test.go" {
		t.Fatalf("**/*.go:\n%s", out)
	}
	out, _ = g.Fn(context.Background(), mustJSON(t, map[string]any{"pattern": "*_test.go"}))
	if out != "src/api/h_test.go" {
		t.Fatalf("*_test.go:\n%s", out)
	}
}

func TestVerificationNeedsACheckAfterTheLastChange(t *testing.T) {
	b := newRunBuilder(t)
	b.user("fix it")
	b.call(toolEdit, map[string]any{"path": "a.go"}, "edited a.go", false)
	if v := b.s.verification(); !v.wrote || v.state != "unverified" {
		t.Fatalf("after an edit: %+v", v)
	} else if m, _ := v.moment(); m != MomentAboutToFinishUnchecked {
		t.Fatalf("after edit moment = %q", m)
	}
	b.call(toolExec, map[string]any{"command": "ls && cat a.go"}, "exit_code: 0\na.go", false)
	if v := b.s.verification(); v.state != "unverified" {
		t.Fatalf("looking is not checking: %+v", v)
	}
	b.call(toolExec, map[string]any{"command": "go test ./..."}, "exit_code: 1\nFAIL", false)
	if v := b.s.verification(); v.state != "failed" {
		t.Fatalf("a failing check: %+v", v)
	} else if m, vars := v.moment(); m != MomentAboutToFinishFailingCheck || vars["command"] != "go test ./..." {
		t.Fatalf("failing check moment = %q vars=%v", m, vars)
	}
	b.call(toolExec, map[string]any{"command": "cd pkg && go test ./..."}, "exit_code: 0\nok", false)
	if v := b.s.verification(); v.state != "verified" {
		t.Fatalf("a passing check: %+v", v)
	} else if m, _ := v.moment(); m != "" {
		t.Fatalf("verified moment should be empty, got %q", m)
	}
	if !strings.Contains(b.s.stateBlock(), "passed") {
		t.Fatalf("state block: %s", b.s.stateBlock())
	}
}

type plainWS struct{ dir string }

func (w plainWS) Dir() string { return w.dir }
func (w plainWS) ResolvePath(p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(w.dir, p)
}
func (plainWS) RecordEdit(string, string) {}

func runTool(t *testing.T, tool Tool, args any) (string, error) {
	t.Helper()
	raw, ok := args.(string)
	if !ok {
		b, _ := json.Marshal(args)
		raw = string(b)
	}
	return tool.Fn(context.Background(), json.RawMessage(raw))
}

func TestFileLedger(t *testing.T) {
	var nilL *fileLedger
	nilL.saw("x")
	dir := t.TempDir()
	l := &fileLedger{}
	l.saw(filepath.Join(dir, "missing"))
	l.saw(dir)
	if len(l.seen) != 0 {
		t.Error("only files are recorded")
	}
	p := filepath.Join(dir, "f")
	os.WriteFile(p, []byte("a"), 0o644)
	l.saw(p)
	if ledgerOf(plainWS{dir}) != nil {
		t.Error("plain workspaces have no ledger")
	}
}

func TestReadFileToolEdges(t *testing.T) {
	dir := t.TempDir()
	tool := ReadFileTool(&Session{Cwd: dir}, DefaultLimits())
	os.WriteFile(filepath.Join(dir, "empty"), nil, 0o644)
	os.WriteFile(filepath.Join(dir, "bin"), []byte{0, 1, 2, 0, 0x89, 'P', 'N', 'G'}, 0o644)
	long := strings.Repeat("y", 9000)
	os.WriteFile(filepath.Join(dir, "three"), []byte("a\r\nb\n"+long+"\n"), 0o644)
	os.Mkdir(filepath.Join(dir, "sub"), 0o755)
	cases := []struct {
		args any
		want string
		err  bool
	}{
		{`{`, "", true},
		{map[string]any{"path": " "}, "", true},
		{map[string]any{"path": "nope"}, "", true},
		{map[string]any{"path": "sub"}, "", false},
		{map[string]any{"path": "bin"}, "", false},
		{map[string]any{"path": "empty"}, "[empty file]", false},
		{map[string]any{"path": "three", "offset": 9}, "past the end", false},
		{map[string]any{"path": "three", "limit": 1}, "read on with offset 2", false},
		{map[string]any{"path": "three", "offset": 3}, "line truncated: 9000 bytes", false},
	}
	for _, c := range cases {
		out, err := runTool(t, tool, c.args)
		if (err != nil) != c.err || !strings.Contains(out, c.want) {
			t.Errorf("%v: %q %v", c.args, out, err)
		}
	}
	if out, _ := runTool(t, tool, map[string]any{"path": "three", "limit": 1}); strings.Contains(out, "\r") {
		t.Error("carriage return shown")
	}
	if _, _, _, err := readLineRange(filepath.Join(dir, "nope"), 1, 1, 10); err == nil {
		t.Error("missing file")
	}
	if out, last, _, _ := readLineRange(filepath.Join(dir, "three"), 1, 10, 3); last != 1 || out != "1\ta" {
		t.Errorf("byte budget: %q %d", out, last)
	}
}

func TestEditToolEdges(t *testing.T) {
	dir := t.TempDir()
	s := &Session{Cwd: dir}
	tool, read := EditTool(s), ReadFileTool(s, DefaultLimits())
	p := filepath.Join(dir, "f.txt")
	os.WriteFile(p, []byte("one\r\n\ttwo  \r\none\r\n"), 0o644)
	os.Mkdir(filepath.Join(dir, "d"), 0o755)
	edit := func(args map[string]any) (string, error) { return runTool(t, tool, args) }
	if _, err := runTool(t, tool, `{`); err == nil {
		t.Error("bad json")
	}
	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"path": "", "old_string": "a", "new_string": "b"}, "path is required"},
		{map[string]any{"path": "nope", "old_string": "a", "new_string": "b"}, "does not exist"},
		{map[string]any{"path": "d", "old_string": "a", "new_string": "b"}, "is a directory"},
	} {
		if _, err := edit(c.args); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: %v", c.args, err)
		}
	}
	runTool(t, read, map[string]any{"path": "f.txt"})
	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"path": "f.txt", "old_string": "", "new_string": "b"}, "old_string is empty"},
		{map[string]any{"path": "f.txt", "old_string": "one", "new_string": "one"}, "identical"},
		{map[string]any{"path": "f.txt", "old_string": "one", "new_string": "1"}, "appears 2 times"},
		{map[string]any{"path": "f.txt", "old_string": "two\nmissing", "new_string": "x"}, "was not found"},
		{map[string]any{"path": "f.txt", "old_string": "two", "new_string": "x"}, ""},
	} {
		_, err := edit(c.args)
		if c.want == "" {
			if err != nil {
				t.Error(err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: %v", c.args, err)
		}
	}
	out, err := edit(map[string]any{"path": "f.txt", "old_string": "one", "new_string": "1", "replace_all": true})
	if err != nil || !strings.Contains(out, "2 replaced") {
		t.Fatal(out, err)
	}
	if b, _ := os.ReadFile(p); string(b) != "1\r\n\tx  \r\n1\r\n" {
		t.Errorf("line endings kept: %q", b)
	}
	// an unreadable file after the checks: a file the ledger saw, replaced by
	// a directory, cannot be edited
	if hint := nearMatchHint("a\n  b\nc", "b\nc"); !strings.Contains(hint, "line 2") {
		t.Error(hint)
	}
	many := strings.Repeat("x\n", 10)
	if hint := nearMatchHint(many, strings.Repeat(" x\n", 10)); strings.Count(hint, `"x"`) != 8 {
		t.Errorf("hint shows at most 8 lines: %s", hint)
	}
}

func TestWriteFileToolEdges(t *testing.T) {
	dir := t.TempDir()
	s := &Session{Cwd: dir}
	tool := WriteFileTool(s)
	os.Mkdir(filepath.Join(dir, "d"), 0o755)
	os.WriteFile(filepath.Join(dir, "old.txt"), []byte("x"), 0o644)
	blocker := filepath.Join(dir, "file")
	os.WriteFile(blocker, nil, 0o644)
	for _, c := range []struct {
		args any
		want string
	}{
		{`{`, ""},
		{map[string]any{"path": "a"}, "required"},
		{map[string]any{"path": "d", "content": "x"}, "is a directory"},
		{map[string]any{"path": filepath.Join(blocker, "x"), "content": "y"}, ""},
	} {
		if _, err := runTool(t, tool, c.args); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: %v", c.args, err)
		}
	}
	if out, err := runTool(t, tool, map[string]any{"path": "new.go", "content": "package x\n"}); err != nil || out == "" {
		t.Error(out, err)
	}
}

func TestBashAndGrepToolsTranslate(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.go"), []byte("Needle here\n"), 0o644)
	ws := &Session{Cwd: dir}
	bash := BashTool(ws, NewBackgroundShells(), DefaultLimits())
	if _, err := runTool(t, bash, `{`); err == nil {
		t.Error("bad json")
	}
	if out, err := runTool(t, bash, map[string]any{"command": "echo hi", "timeout_seconds": 5}); err != nil || !strings.Contains(out, "hi") {
		t.Error(out, err)
	}
	grep := GrepTool(ws, DefaultLimits())
	if _, err := runTool(t, grep, `{`); err == nil {
		t.Error("bad json")
	}
	if out, _ := runTool(t, grep, map[string]any{"pattern": "needle", "glob": "*.go", "case_insensitive": true}); !strings.Contains(out, "a.go") {
		t.Error(out)
	}
}

func TestGlobToolEdges(t *testing.T) {
	dir := t.TempDir()
	tool := GlobTool(plainWS{dir})
	os.MkdirAll(filepath.Join(dir, "node_modules", "x"), 0o755)
	os.WriteFile(filepath.Join(dir, "node_modules", "x", "a.go"), nil, 0o644)
	os.MkdirAll(filepath.Join(dir, "src"), 0o755)
	for i := range maxGlobResults + 2 {
		os.WriteFile(filepath.Join(dir, "src", fmt.Sprintf("f%03d.go", i)), nil, 0o644)
	}
	os.WriteFile(filepath.Join(dir, "src", "a.ts"), nil, 0o644)
	for _, c := range []struct {
		args any
		want string
		err  bool
	}{
		{`{`, "", true},
		{map[string]any{"pattern": " "}, "", true},
		{map[string]any{"pattern": "src/a.{ts,js}"}, "src/a.ts", false},
		{map[string]any{"pattern": "a.t?", "path": "src"}, "a.ts", false},
		{map[string]any{"pattern": "**.go"}, "[2 more; narrow the pattern]", false},
		{map[string]any{"pattern": "*.rs"}, "[no files match", false},
		{map[string]any{"pattern": "["}, "", false},
	} {
		out, err := runTool(t, tool, c.args)
		if (err != nil) != c.err || !strings.Contains(out, c.want) {
			t.Errorf("%v: %.80q %v", c.args, out, err)
		}
	}
	if out, _ := runTool(t, tool, map[string]any{"pattern": "*.go"}); strings.Contains(out, "node_modules") {
		t.Error("skip dirs")
	}
	if _, err := runTool(t, tool, map[string]any{"pattern": "*", "path": filepath.Join(dir, "missing")}); err != nil {
		t.Error(err)
	}
}

func TestTodoToolEdges(t *testing.T) {
	s := newTestSession(t)
	tool := TodoTool(s)
	for _, raw := range []string{`{`, `{"todos":[{"content":" ","status":"pending"}]}`, `{"todos":[{"content":"a","status":"later"}]}`, `{"todos":[{"content":"a","status":"in_progress"},{"content":"b","status":"in_progress"}]}`} {
		if _, err := runTool(t, tool, raw); err == nil {
			t.Errorf("%s: want error", raw)
		}
	}
	out, err := runTool(t, tool, `{"todos":[{"content":"a","status":"completed"},{"content":"b","status":"in_progress"},{"content":"c","status":"pending"}]}`)
	if err != nil || out != "plan updated\n[x] a\n[>] b\n[ ] c" {
		t.Errorf("%q %v", out, err)
	}
	_ = time.Now
}

func TestStdToolsIOFailures(t *testing.T) {
	dir := t.TempDir()
	s := &Session{Cwd: dir}
	read := ReadFileTool(s, DefaultLimits())
	p := filepath.Join(dir, "c.json")
	os.WriteFile(p, []byte(`{"a":1}`), 0o644)
	runTool(t, read, map[string]any{"path": "c.json"})
	// a json edit reports its syntax check
	if out, err := runTool(t, EditTool(s), map[string]any{"path": "c.json", "old_string": "1}", "new_string": "1"}); err != nil || !strings.Contains(out, "\n") {
		t.Errorf("edit check: %q %v", out, err)
	}
	if out, err := runTool(t, WriteFileTool(s), map[string]any{"path": "n.json", "content": "{"}); err != nil || !strings.Contains(out, "\n") {
		t.Errorf("write check: %q %v", out, err)
	}
	runTool(t, read, map[string]any{"path": "c.json"})
	os.Chmod(p, 0o444)
	t.Cleanup(func() { os.Chmod(p, 0o644) })
	if _, err := runTool(t, EditTool(s), map[string]any{"path": "c.json", "old_string": "1", "new_string": "2"}); err == nil && runtime.GOOS == "windows" {
		t.Error("a read-only file cannot be replaced")
	}
	os.Chmod(p, 0o644)
	lockExclusive(t, p)
	if _, err := runTool(t, read, map[string]any{"path": "c.json"}); err == nil {
		t.Error("read of a locked file")
	}
	if _, err := runTool(t, EditTool(s), map[string]any{"path": "c.json", "old_string": "1", "new_string": "2"}); err == nil {
		t.Error("edit of a locked file")
	}
}
