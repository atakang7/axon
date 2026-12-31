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
		"github.com/atakang7/axon/v2/plug",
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

// TestRuntimeNoOpenRouter ensures the runtime contains no OpenRouter name,
// address, field, or product-specific switch. OpenRouter lives in plug/openrouter.
func TestRuntimeNoOpenRouter(t *testing.T) {
	forbidden := []string{
		"openrouter",
		"WebSearch",
		"web_search",
		"ProviderSort",
		"provider_sort",
		"ProviderZDR",
		"provider_zdr",
		"MiddleOut",
		"middle_out",
		"Verbosity",
		"NewFreeFirstClient",
		"freeFirstClient",
		"costRouter",
		"RoutingConfig",
		"DefaultReferer",
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(".", name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		src := string(data)
		lower := strings.ToLower(src)
		for _, tok := range forbidden {
			if tok == "openrouter" {
				if strings.Contains(lower, tok) {
					t.Errorf("%s mentions %q; runtime must stay provider-agnostic", name, tok)
				}
				continue
			}
			if strings.Contains(src, tok) {
				t.Errorf("%s contains OpenRouter-specific identifier %q; move it to plug/openrouter", name, tok)
			}
		}
	}
}
