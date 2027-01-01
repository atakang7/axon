// Package axon_test checks how the parts of Axon fit together.
package axon_test

import (
	"encoding/json"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const module = "github.com/atakang7/axon/v2/"

// windows are what a person can close while the agent keeps working.
var windows = []string{"terminal", "voice", "extension", "chrome-extension", "mobile", "desktop"}

// parts is every folder with Go code and what it may know of the others.
var parts = map[string][]string{
	"runtime":   {"internal"},
	"internal":  {},
	"plug":      {"runtime", "internal"},
	"daemon":    {"acp", "plug", "internal"},
	"acp":       {},
	"coder":     {"acp", "runtime", "plug", "daemon", "internal"},
	"terminal":  {"acp", "coder", "runtime", "daemon", "internal"},
	"extension": {"coder", "runtime", "internal"},
	"voice":     {"acp", "runtime", "plug", "daemon", "internal"},
	"mobile":    {"acp", "daemon", "internal"},
	"desktop":   {"acp", "daemon", "internal"},
	"pchelper":  {"internal"},
}

// notParts hold no part of Axon: programs put the parts together, and the bench
// only measures them.
var notParts = []string{"cmd", "bench"}

// theDaemonsDoors are the sockets of the daemon a plug fills.
var theDaemonsDoors = []string{"daemon/node"}

// theDaemonsAgentSide are the pieces of the daemon an agent plugs in: the
// tools that reach other devices, and the note that it is alive.
var theDaemonsAgentSide = []string{"daemon/tools", "daemon/presence"}

func TestEveryPartKnowsOnlyWhatItMay(t *testing.T) {
	seen := map[string]bool{}
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if name := d.Name(); path != "." && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		path = filepath.ToSlash(path)
		part, _, inside := strings.Cut(path, "/")
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || !inside || slices.Contains(notParts, part) {
			return nil
		}
		may, known := parts[part]
		if !known {
			t.Errorf("%s: nobody said which part this is", path)
			return nil
		}
		seen[part] = true
		if slices.ContainsFunc(theDaemonsAgentSide, func(dir string) bool { return strings.HasPrefix(path, dir+"/") }) {
			may = append(slices.Clone(may), "runtime")
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imp := range file.Imports {
			other, ours := strings.CutPrefix(strings.Trim(imp.Path.Value, `"`), module)
			if !ours {
				continue
			}
			if part == "plug" && slices.Contains(theDaemonsDoors, other) {
				continue
			}
			other, _, _ = strings.Cut(other, "/")
			if other != part && !slices.Contains(may, other) {
				t.Errorf("%s uses %s", path, other)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for part := range parts {
		if !seen[part] {
			t.Errorf("no code in %s/", part)
		}
	}
}

// A window reaches an agent only through this machine's daemon, never by the
// agent's own door.
func TestNoWindowKnocksOnAnAgentsDoor(t *testing.T) {
	for _, window := range windows {
		err := filepath.WalkDir(window, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				if err == nil && d.Name() == "node_modules" {
					return filepath.SkipDir
				}
				return err
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			code, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for _, door := range []string{"acp.DoorPath", "acp.ListDoors", "coder/serve"} {
				if strings.Contains(string(code), door) {
					t.Errorf("%s uses %s", path, door)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// Only the daemon looks for other machines: an agent asks it, and the database's
// password stays with it.
func TestAnAgentHasNoRoadOfItsOwn(t *testing.T) {
	for _, part := range []string{"coder", "runtime", "plug", "daemon/tools"} {
		err := filepath.WalkDir(part, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			code, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for _, road := range []string{"client.Envs{", "client.Configured", "client.Offer", "CLICKHOUSE_PASSWORD"} {
				if strings.Contains(string(code), road) {
					t.Errorf("%s uses %s", path, road)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// Each window is built with the folders of the others taken away.
func TestEachWindowStandsAlone(t *testing.T) {
	here, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for _, window := range []string{"terminal", "voice", "extension", "mobile"} {
		t.Run(window, func(t *testing.T) {
			t.Parallel()
			gone := map[string]string{}
			for _, other := range windows {
				if other == window {
					continue
				}
				err := filepath.WalkDir(filepath.Join(here, other), func(path string, d fs.DirEntry, err error) error {
					if err == nil && d.IsDir() && d.Name() == "node_modules" {
						return filepath.SkipDir
					}
					if err == nil && !d.IsDir() {
						gone[path] = "" // the go command takes this file as deleted
					}
					return err
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			data, err := json.Marshal(map[string]any{"Replace": gone})
			if err != nil {
				t.Fatal(err)
			}
			overlay := filepath.Join(t.TempDir(), "overlay.json")
			if err := os.WriteFile(overlay, data, 0o600); err != nil {
				t.Fatal(err)
			}
			if out, err := exec.Command("go", "build", "-overlay", overlay, "./"+window+"/...").CombinedOutput(); err != nil {
				t.Errorf("%v\n%s", err, out)
			}
		})
	}
}
