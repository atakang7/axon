package axon

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRuntimeImportBoundaries ensures the core runtime library (runtime/, package axon)
// never pulls in higher-level product packages (voice, coding, env daemon,
// or tailscale). Keep dependencies one-way.
func TestRuntimeImportBoundaries(t *testing.T) {
	forbiddenExact := []string{
		"github.com/atakang7/axon/v2/env",
	}
	forbidden := []string{
		"github.com/atakang7/axon/v2/voice",
		"github.com/atakang7/axon/v2/coding",
		"github.com/atakang7/axon/v2/env/cli",
		"github.com/atakang7/axon/v2/env/control",
		"github.com/atakang7/axon/v2/env/cycle",
		"github.com/atakang7/axon/v2/env/feedback",
		"github.com/atakang7/axon/v2/env/fleet",
		"github.com/atakang7/axon/v2/env/roster",
		"github.com/atakang7/axon/v2/env/presence",
		"github.com/atakang7/axon/v2/plug/tailscale",
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(".", name), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, imp := range f.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			for _, bad := range forbiddenExact {
				if path == bad {
					t.Errorf("%s imports forbidden package %q; keep runtime decoupled from higher-level components", name, path)
				}
			}
			for _, bad := range forbidden {
				if path == bad || strings.HasPrefix(path, bad+"/") {
					t.Errorf("%s imports forbidden package %q; keep runtime decoupled from higher-level components", name, path)
				}
			}
		}
	}
}
