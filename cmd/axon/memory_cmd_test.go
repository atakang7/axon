package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
