package env

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

// The daemon is the ground under every agent, so it may use nothing of axon.
func TestEnvImportsNothingOfAxon(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	if len(files) == 0 {
		t.Fatal("no files checked")
	}
	for _, f := range files {
		ast, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, im := range ast.Imports {
			if strings.Contains(im.Path.Value, "atakang7/axon") {
				t.Errorf("%s imports %s; env/ must stand alone", f, im.Path.Value)
			}
		}
	}
}
