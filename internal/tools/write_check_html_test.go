package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A page's inline module script is syntax-checked like a .js file, and a
// passing write says which checks ran so the model does not repeat them.
func TestAfterWriteChecksInlineScripts(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.html")
	_ = os.WriteFile(bad, []byte(`<script type="module">import * as T from 'x'; const a = ;</script>`), 0o644)
	if got := afterWrite(context.Background(), []string{bad}); !strings.Contains(got, "FAILED") || !strings.Contains(got, "inline <script> #1") {
		t.Fatalf("broken inline script passed: %q", got)
	}
	good := filepath.Join(dir, "good.html")
	_ = os.WriteFile(good, []byte(`<script type="module">import * as T from 'x'; const a = 1;</script><script src="a.js"></script>`), 0o644)
	if got := afterWrite(context.Background(), []string{good}); !strings.Contains(got, "check: ok (node --check of inline scripts)") {
		t.Fatalf("good page: %q", got)
	}
}
