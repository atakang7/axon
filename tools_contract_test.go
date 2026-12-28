package axon

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func use(t *testing.T, tool Tool, args map[string]any) (string, error) {
	t.Helper()
	return tool.Fn(context.Background(), mustJSON(t, args))
}

func place(t *testing.T, files map[string]string) (*fakeWorkspace, string) {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return newFakeWorkspace(dir), dir
}

func TestALongLineIsNeverCutInsideALetter(t *testing.T) {
	ws, _ := place(t, map[string]string{"a.txt": strings.Repeat("a", 8191) + "ışık\nsecond\n"})
	out, err := use(t, ReadFileTool(ws, Limits{}), map[string]any{"path": "a.txt"})
	if err != nil || !utf8.ValidString(out) || !strings.Contains(out, "[line truncated") || !strings.Contains(out, "2\tsecond") {
		t.Errorf("valid %v, %v, ends %q", utf8.ValidString(out), err, out[max(0, len(out)-60):])
	}
}

// Both ways of finding files read a pattern the same way.
func TestWhatAPatternMatches(t *testing.T) {
	for _, c := range []struct {
		pattern, file string
		want          bool
	}{
		{"*.go", "a/b.go", true},
		{"a,b.txt", "a,b.txt", true},
		{"a,b.txt", "a", false},
		{"a,b.txt", "b.txt", false},
		{"*.{ts,tsx}", "src/a.tsx", true},
		{"{a,{b,c}}.txt", "c.txt", true},
		{"src/**/*.ts", "src/a.ts", true},
		{"src/**/*.ts", "src/x/y/a.ts", true},
		{"src/**/*.ts", "lib/a.ts", false},
		{"src/**", "src/x/y", true},
		{"[ab].txt", "b.txt", true},
		{"[a-c]1", "d1", false},
		{"[!a].txt", "b.txt", true},
		{"[!a].txt", "a.txt", false},
		{"a}b", "a}b", true},
		{"a{b", "a{b", true},
		{"a[b", "a[b", true},
		{"a?c", "aıc", true},
		{"ışık.*", "ışık.md", true},
	} {
		re, err := globRegexp(c.pattern)
		if err != nil {
			t.Errorf("%s: %v", c.pattern, err)
			continue
		}
		if re.MatchString(c.file) != c.want || globsAllow(c.file, []string{c.pattern}, nil) != c.want {
			t.Errorf("%s on %s: want %v", c.pattern, c.file, c.want)
		}
	}
}

func TestAMissingFolderIsSaid(t *testing.T) {
	ws, _ := place(t, map[string]string{"a.txt": "x"})
	if out, err := use(t, GlobTool(ws), map[string]any{"pattern": "*.txt", "path": "gone"}); err == nil {
		t.Errorf("said %q", out)
	}
	if out, err := searchFallback(context.Background(), ws, DefaultLimits(), searchInput{Query: "x", Path: "gone"}, true); err == nil {
		t.Errorf("said %q", out)
	}
	stopped, stop := context.WithCancel(context.Background())
	stop()
	if out, err := GlobTool(ws).Fn(stopped, mustJSON(t, map[string]any{"pattern": "*.txt"})); err == nil {
		t.Errorf("went on after the stop: %q", out)
	}
}

func TestFilesTooLargeToSearchAreSaid(t *testing.T) {
	ws, _ := place(t, map[string]string{"big.txt": strings.Repeat("needle\n", 400_000), "a.txt": "x"})
	out, err := searchFallback(context.Background(), ws, DefaultLimits(), searchInput{Query: "needle", Path: "."}, true)
	if err != nil || !strings.Contains(out, "1 files over 2 MB were not searched") {
		t.Errorf("%v, %q", err, out)
	}
}

func TestAnEditIsRecordedOnceAndAFailedOneNever(t *testing.T) {
	ws, dir := place(t, map[string]string{"a.txt": "one\ntwo\ntwo\n"})
	for _, bad := range []map[string]any{
		{"path": "a.txt", "old_string": "three", "new_string": "x"},
		{"path": "a.txt", "old_string": "two", "new_string": "x"},
		{"path": "a.txt", "old_string": "one", "new_string": "one"},
		{"path": "a.txt", "old_string": "", "new_string": "x"},
		{"path": "gone.txt", "old_string": "a", "new_string": "x"},
		{"path": ".", "old_string": "a", "new_string": "x"},
	} {
		if out, err := use(t, EditTool(ws), bad); err == nil {
			t.Errorf("%v: %q", bad, out)
		}
	}
	if n := len(ws.editsSnapshot()); n != 0 {
		t.Errorf("%d failed edits recorded", n)
	}
	if _, err := use(t, EditTool(ws), map[string]any{"path": "a.txt", "old_string": "one", "new_string": "ONE"}); err != nil {
		t.Fatal(err)
	}
	if _, err := use(t, WriteFileTool(ws), map[string]any{"path": "new/b.txt", "content": "b"}); err != nil {
		t.Fatal(err)
	}
	if n := len(ws.editsSnapshot()); n != 2 {
		t.Errorf("%d records of two changes", n)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(b) != "ONE\ntwo\ntwo\n" {
		t.Errorf("holds %q", b)
	}
}

func TestAChangeIsTakenBackByteForByte(t *testing.T) {
	s, dir := stdSession(t)
	p := filepath.Join(dir, "a.txt")
	was := "one\r\ntwo\r\nno newline at the end"
	if err := os.WriteFile(p, []byte(was), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := use(t, EditTool(s), map[string]any{"path": "a.txt", "old_string": "one\ntwo", "new_string": "1\n2"}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "1\r\n2\r\nno newline at the end" {
		t.Errorf("holds %q", b)
	}
	if info, _ := os.Stat(p); runtime.GOOS != "windows" && info.Mode().Perm() != 0o755 {
		t.Errorf("a program is no longer one: %v", info.Mode())
	}
	e, ok := s.Undo()
	if !ok || e.Before != was {
		t.Errorf("remembers %+v", e)
	}
}

func TestHalfAFileDoesNotReplaceTheWhole(t *testing.T) {
	ws, dir := place(t, map[string]string{"a.txt": strings.Repeat("a line\n", 100), "small.txt": "a\nb\n"})
	_, err := use(t, WriteFileTool(ws), map[string]any{"path": "a.txt", "content": "a line\n"})
	if err == nil || !strings.Contains(err.Error(), "with edit") || strings.Contains(err.Error(), "replace_") {
		t.Errorf("%v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); len(b) != 700 {
		t.Errorf("%d bytes left", len(b))
	}
	if _, err := use(t, WriteFileTool(ws), map[string]any{"path": "small.txt", "content": "a"}); err != nil {
		t.Error(err)
	}
}

func TestAChangeSaysWhatItBroke(t *testing.T) {
	ws, _ := place(t, map[string]string{"go.mod": "module x\n\ngo 1.21\n", "a.go": "package x\n\nfunc A() int { return 1 }\n"})
	edit := map[string]any{"path": "a.go", "old_string": "return 1", "new_string": "return missing"}
	out, err := use(t, EditTool(ws), edit)
	if err != nil || !strings.Contains(out, "undefined: missing") {
		t.Errorf("a package that no longer builds: %q %v", out, err)
	}
	out, err = use(t, WriteFileTool(ws), map[string]any{"path": "b.go", "content": "package x\n\nfunc {\n"})
	if err != nil || strings.Count(out, "\n") == 0 {
		t.Errorf("broken syntax: %q %v", out, err)
	}
	ctx := withDeferCheck(context.Background())
	out, err = WriteFileTool(ws).Fn(ctx, mustJSON(t, map[string]any{"path": "c.go", "content": "package x\n\nfunc {\n"}))
	if err != nil || strings.Contains(out, "\n") {
		t.Errorf("checked though more is to come: %q %v", out, err)
	}
}

// Whatever a tool is sent, it answers, soon, and changes nothing outside.
func FuzzWhateverAToolIsAsked(f *testing.F) {
	for _, s := range []string{`{}`, `null`, `[]`, `{"path":"a.txt"}`, `{"path":"a.txt","offset":-1,"limit":-5}`, `{"path":"a.txt","old_string":"a","new_string":""}`,
		`{"pattern":"[","path":"."}`, `{"pattern":"**/{a,b"}`, `{"path":"\u0000"}`, `{"shell_id":"x"}`, `{"pattern":"(a*)*$","glob":"[!"}`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, args []byte) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a\nışık\r\nb"), 0o600); err != nil {
			t.Fatal(err)
		}
		ws := inside{newFakeWorkspace(dir), dir}
		shells := NewBackgroundShellsAt(filepath.Join(dir, "log"))
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		for _, tool := range []Tool{ReadFileTool(ws, Limits{}), GlobTool(ws), EditTool(ws), WriteFileTool(ws),
			BashOutputTool(shells, Limits{}), KillShellTool(shells, Limits{})} {
			out, err := tool.Fn(ctx, args)
			if ctx.Err() != nil {
				t.Fatalf("%s never answers", tool.Name)
			}
			if err == nil && out == "" {
				t.Errorf("%s says nothing", tool.Name)
			}
		}
	})
}

// inside keeps made-up paths in one folder.
type inside struct {
	Workspace
	dir string
}

func (w inside) ResolvePath(p string) string { return filepath.Join(w.dir, filepath.Join("/", p)) }
