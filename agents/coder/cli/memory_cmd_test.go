package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/atakang7/axon/agents/coder/host/hosttest"
)

func TestMdMemoryParsing(t *testing.T) {
	dir := t.TempDir()
	projDir := filepath.Join(dir, "myproj", "memory")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Valid feedback record with CRLF and body
	p1 := filepath.Join(projDir, "rule1.md")
	_ = os.WriteFile(p1, []byte("---\r\nname: no-mocks\r\ntype: feedback\r\ndescription: Use real DB in tests\r\n---\r\nAlways test against SQLite.\r\n"), 0o644)
	rec, ok := mdMemory(p1)
	if !ok {
		t.Fatalf("expected valid feedback record")
	}
	if rec.Kind != "rule" || rec.Key != "no-mocks" || rec.Scope != "project:myproj" {
		t.Fatalf("unexpected record: %+v", rec)
	}
	if !strings.Contains(rec.Text, "Use real DB in tests — Always test against SQLite.") {
		t.Fatalf("unexpected text: %q", rec.Text)
	}

	// Missing description should NOT produce leading " — "
	p2 := filepath.Join(projDir, "taste1.md")
	_ = os.WriteFile(p2, []byte("---\nname: concise\ntype: user\n---\nKeep replies short.\n"), 0o644)
	rec2, ok := mdMemory(p2)
	if !ok {
		t.Fatalf("expected valid user record")
	}
	if strings.HasPrefix(rec2.Text, " — ") || rec2.Text != "Keep replies short." {
		t.Fatalf("unexpected text without description: %q", rec2.Text)
	}

	// MEMORY.md and job-form files are skipped
	pMem := filepath.Join(projDir, "MEMORY.md")
	_ = os.WriteFile(pMem, []byte("---\nname: idx\ntype: feedback\n---\nhi"), 0o644)
	if _, ok := mdMemory(pMem); ok {
		t.Errorf("MEMORY.md should be skipped")
	}
	pJob := filepath.Join(projDir, "job-form-notes.md")
	_ = os.WriteFile(pJob, []byte("---\nname: jf\ntype: user\n---\nhi"), 0o644)
	if _, ok := mdMemory(pJob); ok {
		t.Errorf("job-form file should be skipped")
	}

	// Unknown type ("reference") is skipped
	pRef := filepath.Join(projDir, "ref.md")
	_ = os.WriteFile(pRef, []byte("---\nname: r\ntype: reference\n---\npointer"), 0o644)
	if _, ok := mdMemory(pRef); ok {
		t.Errorf("reference type should be skipped")
	}
}

func TestSplitListAndOneLineText(t *testing.T) {
	got := splitList(" a, b ,, c ")
	if len(got) != 3 || got[0] != "a" || got[1] != "b" || got[2] != "c" {
		t.Fatalf("splitList = %v", got)
	}

	// oneLineText edge cases including n <= 0 (must not panic) and UTF-8
	if s := oneLineText("hello world", 0); s != "" {
		t.Errorf("oneLineText(n=0) = %q, want empty", s)
	}
	if s := oneLineText("hello world", -5); s != "" {
		t.Errorf("oneLineText(n=-5) = %q, want empty", s)
	}
	if s := oneLineText("hello", 1); s != "…" {
		t.Errorf("oneLineText(n=1) = %q, want …", s)
	}
	if s := oneLineText("  hello\n\tworld  ", 20); s != "hello world" {
		t.Errorf("oneLineText collapse = %q", s)
	}
	if s := oneLineText("şğüöçı1234", 5); s != "şğüö…" {
		t.Errorf("oneLineText utf8 = %q, want şğüö…", s)
	}
}

func TestMemoryCmdEndToEnd(t *testing.T) {
	e := hosttest.New(t)
	mem := func(args ...string) (string, error) {
		var err error
		out, _ := hosttest.Output(t, func() { err = memoryCmd(args) })
		return out, err
	}
	if _, err := mem(); err == nil {
		t.Error("no subcommand must fail")
	}
	if _, err := mem("bogus"); err == nil {
		t.Error("unknown subcommand must fail")
	}
	if _, err := mem("add", "-nope"); err == nil {
		t.Error("bad add flag must fail")
	}
	if _, err := mem("migrate", "-nope"); err == nil {
		t.Error("bad migrate flag must fail")
	}
	if _, err := mem("add", "-key", "x"); err == nil {
		t.Error("empty text must fail")
	}

	out, err := mem("add", "-key", "style", "-about", "project:work", "-forms", "ui, panel", "prefer", "short", "answers")
	if err != nil || !strings.Contains(out, "active") {
		t.Fatalf("add = %q, %v", out, err)
	}
	if out, err = mem("add", "-key", "tone", "keep", "it", "calm"); err != nil {
		t.Fatalf("add global = %q, %v", out, err)
	}

	dir := filepath.Join(e.Root, "proj", "memory")
	e.WriteFile(t, filepath.Join(dir, "a.md"), "---\nname: tabs\ndescription: use tabs\ntype: feedback\n---\nAlways tabs.\n")
	e.WriteFile(t, filepath.Join(dir, "b.md"), "---\nname: link\ntype: reference\n---\nhttp://x\n")
	if out, err = mem("import", dir); err != nil || !strings.Contains(out, "imported 1") {
		t.Errorf("import = %q, %v", out, err)
	}

	if out, err = mem("list"); err != nil || !strings.Contains(out, "style") {
		t.Errorf("list = %q, %v", out, err)
	}
	if out, _ = mem("list", "superseded"); strings.Contains(out, "style") {
		t.Errorf("filtered list = %q", out)
	}
	if out, _ = mem("list", "all"); !strings.Contains(out, "tabs") {
		t.Errorf("list all = %q", out)
	}
	if out, err = mem("search", "short", "answers"); err != nil || !strings.Contains(out, "short answers") {
		t.Errorf("search = %q, %v", out, err)
	}

	if out, err = mem("migrate", "-dry-run"); err != nil || !strings.Contains(out, "dry run") {
		t.Errorf("migrate dry = %q, %v", out, err)
	}
	if out, err = mem("migrate"); err != nil || !strings.Contains(out, "written") {
		t.Errorf("migrate = %q, %v", out, err)
	}
}

func TestMemoryCmdOpenErrors(t *testing.T) {
	e := hosttest.New(t)
	e.WriteFile(t, filepath.Join(e.UserDir, "axon.yaml"), "bogus_field: 1\n")
	if err := memoryCmd([]string{"list"}); err == nil {
		t.Error("invalid settings must fail")
	}
	e.WriteAxon(t, e.LLM.Srv.URL)
	t.Setenv("AXON_MEMORY", e.Root) // a directory, not a store
	if err := memoryCmd([]string{"list"}); err == nil {
		t.Error("unopenable store must fail")
	}
}
