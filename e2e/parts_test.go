package e2e

import (
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// parts is every piece of Axon and what it may know of the others. Each is a
// module of its own, so Go refuses the rest.
var parts = map[string][]string{
	"acp":            {},
	"runtime":        {},
	"daemon":         {"acp"},
	"launcher":       {"acp"},
	"plugs":          {"acp", "runtime"},
	"agents/coder":   {"acp", "runtime", "plugs"},
	"agents/voice":   {"acp", "runtime", "plugs"},
	"apps/desktop":   {"acp"},
	"apps/mobile":    {"acp"},
	"apps/terminal":  {"acp"},
	"apps/voice":     {"acp"},
	"tools/chrome":   {"acp"},
	"tools/pchelper": {"acp"},
}

var requires = regexp.MustCompile(`(?m)^(?:require )?\s*github\.com/atakang7/axon/(\S+) v`)

// each calls do with every file of dir that is ours.
func each(t *testing.T, dir string, do func(path string)) {
	t.Helper()
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name := d.Name(); d.IsDir() && path != dir && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "testdata") {
			return filepath.SkipDir
		}
		if !d.IsDir() {
			do(filepath.ToSlash(path))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestEveryPartKnowsOnlyWhatItMay(t *testing.T) {
	found := map[string]bool{}
	each(t, "..", func(path string) {
		part, ok := strings.CutSuffix(strings.TrimPrefix(path, "../"), "/go.mod")
		if !ok || part == "e2e" || strings.HasPrefix(part, "bench/") {
			return
		}
		found[part] = true
		may, known := parts[part]
		if !known {
			t.Errorf("%s: nobody said what this piece may know", part)
			return
		}
		mod, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range requires.FindAllStringSubmatch(string(mod), -1) {
			if !slices.Contains(may, r[1]) {
				t.Errorf("%s uses %s", part, r[1])
			}
		}
	})
	for part := range parts {
		if !found[part] {
			t.Errorf("no module in %s/", part)
		}
	}
}

// Each piece builds from its own folder and what its row names, nothing else.
func TestEachPartStandsAlone(t *testing.T) {
	for part := range maps.Keys(parts) {
		if part == "apps/desktop" {
			continue // it needs a window system; its own job builds it
		}
		t.Run(part, func(t *testing.T) {
			t.Parallel()
			cmd := exec.Command("go", "build", "./...")
			cmd.Dir, cmd.Env = filepath.Join("..", part), append(os.Environ(), "GOWORK=off")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("%v\n%s", err, out)
			}
		})
	}
}

// never fails the test for every Go file under dir that holds one of words.
func never(t *testing.T, dir string, words ...string) {
	t.Helper()
	each(t, filepath.Join("..", dir), func(path string) {
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return
		}
		code, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range words {
			if strings.Contains(string(code), w) {
				t.Errorf("%s uses %s", path, w)
			}
		}
	})
}

// An app reaches an agent only through this machine's daemon, never by the
// agent's own door.
func TestNoAppKnocksOnAnAgentsDoor(t *testing.T) {
	never(t, "apps", "acp.DoorPath", "acp.ListDoors")
}

// Only the daemon looks for other machines: an agent asks it, and the database's
// password stays with it. Only a program without a daemon signs in by itself,
// and that is in runtime/internal/records.
func TestAnAgentHasNoRoadOfItsOwn(t *testing.T) {
	roads := []string{"client.Envs{", "client.Configured", "client.Offer", "CLICKHOUSE_PASSWORD"}
	for _, dir := range []string{"agents", "plugs", "daemon/tools"} {
		never(t, dir, roads...)
	}
}
