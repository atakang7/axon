package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGoAndJSONSyntax(t *testing.T) {
	dir := t.TempDir()

	goodGo := filepath.Join(dir, "good.go")
	_ = os.WriteFile(goodGo, []byte("package p\n\nfunc f() int { return 1 }\n"), 0o644)
	if msg := goSyntax(goodGo); msg != "" {
		t.Fatalf("good go file reported error: %q", msg)
	}

	badGo := filepath.Join(dir, "bad.go")
	_ = os.WriteFile(badGo, []byte("package p\n\nfunc f( {\n"), 0o644)
	if msg := goSyntax(badGo); !strings.Contains(msg, "go syntax:") {
		t.Fatalf("bad go file expected syntax error, got %q", msg)
	}

	goodJSON := filepath.Join(dir, "good.json")
	_ = os.WriteFile(goodJSON, []byte(`{"a":1}`), 0o644)
	if msg := jsonSyntax(goodJSON); msg != "" {
		t.Fatalf("good json reported error: %q", msg)
	}

	emptyJSON := filepath.Join(dir, "empty.json")
	_ = os.WriteFile(emptyJSON, []byte("   \n"), 0o644)
	if msg := jsonSyntax(emptyJSON); msg != "" {
		t.Fatalf("empty json reported error: %q", msg)
	}

	// Truncated JSON at EOF (se.Offset == len(data)) must not panic
	eofJSON := filepath.Join(dir, "eof.json")
	_ = os.WriteFile(eofJSON, []byte("{\n  \"a\": 1"), 0o644)
	if msg := jsonSyntax(eofJSON); !strings.Contains(msg, "json (") {
		t.Fatalf("truncated json expected error, got %q", msg)
	}
}

func TestInGoModuleRelativeDir(t *testing.T) {
	// Running inside the axon repo, "." must walk up and find go.mod
	if !inGoModule(".") {
		t.Fatalf("inGoModule(\".\") = false, want true inside repo")
	}
	tmp := t.TempDir()
	if inGoModule(tmp) {
		t.Fatalf("inGoModule(%q) = true, want false outside any module", tmp)
	}
}

func TestAfterWriteJSONAndUnknownExt(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "ok.json")
	_ = os.WriteFile(good, []byte(`{"ok":true}`), 0o644)

	out := afterWrite(context.Background(), []string{good})
	if !strings.Contains(out, "check: ok (json)") {
		t.Fatalf("afterWrite good json = %q", out)
	}

	bad := filepath.Join(dir, "bad.json")
	_ = os.WriteFile(bad, []byte(`{"bad":`), 0o644)
	out = afterWrite(context.Background(), []string{bad})
	if !strings.Contains(out, "check: FAILED") {
		t.Fatalf("afterWrite bad json = %q", out)
	}

	txt := filepath.Join(dir, "notes.txt")
	_ = os.WriteFile(txt, []byte("hello"), 0o644)
	if out := afterWrite(context.Background(), []string{txt}); out != "" {
		t.Fatalf("unknown extension should produce empty check, got %q", out)
	}
}
