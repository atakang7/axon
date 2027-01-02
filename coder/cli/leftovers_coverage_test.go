package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/coder/host/hosttest"
	"github.com/atakang7/axon/v2/plug/files"
	axon "github.com/atakang7/axon/v2/runtime"
)

func TestCostmapAndOpenerLeftovers(t *testing.T) {
	e := hosttest.New(t)

	// costmap: no default trace, unreadable trace.
	if err := costmapCmd([]string{filepath.Join(e.Root, "missing.jsonl")}); err == nil {
		t.Error("missing trace must fail")
	}
	cache, _ := os.UserCacheDir()
	_ = os.MkdirAll(cache, 0o755)
	if err := costmapCmd(nil); err == nil || !strings.Contains(err.Error(), "no trace") {
		t.Errorf("no trace = %v", err)
	}
	if statsDefaultPath() != "" {
		t.Error("no trace dir means no trace")
	}

	// The real browser opener starts a process.
	self, _ := os.Executable()
	c := exec.Command(self, "-test.run=^$")
	if err := startCommand(c); err != nil {
		t.Fatal(err)
	}
	_ = c.Wait()
}

func TestMemoryImportAndMigrateErrors(t *testing.T) {
	e := hosttest.New(t)
	mem := func(args ...string) error {
		var err error
		hosttest.Output(t, func() { err = memoryCmd(args) })
		return err
	}
	dir := filepath.Join(e.Root, "mem")
	e.WriteFile(t, filepath.Join(dir, "plain.md"), "no frontmatter\n")
	e.WriteFile(t, filepath.Join(dir, "open.md"), "---\ntype: user\nno end\n")
	e.WriteFile(t, filepath.Join(dir, "long.md"), "---\ntype: user\n---\n"+strings.Repeat("word ", 100))
	if err := mem("import", dir); err != nil {
		t.Fatal(err)
	}
	r, ok := mdMemory(filepath.Join(dir, "long.md"))
	if !ok || len(strings.Fields(r.Text)) != 80 {
		t.Errorf("long body = %d words", len(strings.Fields(r.Text)))
	}
	e.WriteFile(t, filepath.Join(dir, "bad.md"), "---\ntype: feedback\n---\n<AXON_MEMORY>quoted</AXON_MEMORY>\n")
	if err := mem("import", dir); err == nil {
		t.Error("a record the store rejects must fail the import")
	}

	failWorld(t)
	if err := mem("migrate"); err == nil {
		t.Error("world failure must stop migrate")
	}
}

func TestMigrateMemoryWriteError(t *testing.T) {
	e := hosttest.New(t)
	settings := axon.DefaultSettings()
	settings.Session.DataDir = filepath.Join(e.Root, "data")
	blocker := filepath.Join(e.Root, "file")
	e.WriteFile(t, blocker, "")
	settings.Memory.Path = filepath.Join(blocker, "m.jsonl")
	m, err := axon.OpenMemory(files.Memory(filepath.Join(e.Root, "m.jsonl")), nil)
	if err != nil {
		t.Fatal(err)
	}
	hosttest.Output(t, func() { err = migrateMemory(m, settings, false) })
	if err == nil {
		t.Error("migrate went on without a backup")
	}
}
