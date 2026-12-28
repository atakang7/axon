// Package parts holds the rule for how Axon's parts fit: parts.txt names every
// part, what it is for, and the only other parts it may know.
package parts

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const module = "github.com/atakang7/axon/v2"

// uses reads what every part imports, on every system, tests left out.
func uses(t *testing.T) map[string][]string {
	t.Helper()
	root := filepath.Join("..", "..")
	out := map[string][]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if n := d.Name(); p != root && (strings.HasPrefix(n, ".") || n == "node_modules" || n == "testdata" || n == "docs" || n == "extension" || n == "scripts") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), p, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, filepath.Dir(p))
		if err != nil {
			return err
		}
		part := short(path.Join(module, filepath.ToSlash(rel)))
		if _, ok := out[part]; !ok {
			out[part] = nil
		}
		for _, i := range f.Imports {
			to, _ := strconv.Unquote(i.Path.Value)
			if to == module || strings.HasPrefix(to, module+"/") {
				if to = short(to); !slices.Contains(out[part], to) {
					out[part] = append(out[part], to)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func short(p string) string {
	if p == module {
		return "axon"
	}
	return strings.TrimPrefix(strings.TrimPrefix(p, module+"/"), "internal/")
}

// Each line of parts.txt is "part: other parts it may know  # what it is for".
func TestEveryPartKnowsOnlyWhatItMay(t *testing.T) {
	text, err := os.ReadFile("parts.txt")
	if err != nil {
		t.Fatal(err)
	}
	may := map[string][]string{}
	for _, line := range strings.Split(string(text), "\n") {
		line, what, _ := strings.Cut(strings.TrimSpace(line), "#")
		if strings.TrimSpace(line) == "" {
			continue
		}
		part, rest, ok := strings.Cut(line, ":")
		if !ok || strings.TrimSpace(what) == "" {
			t.Errorf("%q does not say what the part may know and what it is for", line)
		}
		may[part] = strings.Fields(rest)
	}
	have := uses(t)
	for part, others := range have {
		allowed, ok := may[part]
		if !ok {
			t.Errorf("%s is a new part: give it a line in parts.txt", part)
			continue
		}
		for _, o := range others {
			if !slices.Contains(allowed, o) {
				t.Errorf("%s must not know %s", part, o)
			}
		}
		for _, o := range allowed {
			if !slices.Contains(others, o) {
				t.Errorf("%s no longer needs %s: take it off its line", part, o)
			}
		}
	}
	for part := range may {
		if _, ok := have[part]; !ok {
			t.Errorf("%s is gone: take its line out", part)
		}
	}
}
