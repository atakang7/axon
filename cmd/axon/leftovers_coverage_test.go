package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/coder/browser"
	"github.com/atakang7/axon/v2/coder/config"
	"github.com/atakang7/axon/v2/coder/host/hosttest"
	"github.com/atakang7/axon/v2/plug/files"
	axon "github.com/atakang7/axon/v2/runtime"
)

func TestFindBridgeScriptFallbacks(t *testing.T) {
	e := hosttest.New(t)
	tmp := filepath.Join(e.Root, "tmp")
	_ = os.MkdirAll(tmp, 0o755)
	t.Setenv("TMP", tmp)
	t.Setenv("TMPDIR", tmp)
	t.Setenv("TEMP", tmp)

	// No user dir: the embedded script is synced to the temp dir.
	clearUserDir(t)
	if got := browser.FindBridgeScript(); filepath.Dir(got) != tmp {
		t.Errorf("no user dir = %q", got)
	}

	old := browser.EmbeddedMentorBridge
	browser.EmbeddedMentorBridge = nil
	t.Cleanup(func() { browser.EmbeddedMentorBridge = old })
	exeDir := filepath.Join(e.Root, "bin2")
	fakeExeAt(t, filepath.Join(exeDir, "axon"))
	if browser.FindBridgeScript() != "" {
		t.Error("nothing installed must find nothing")
	}
	e.WriteFile(t, filepath.Join(exeDir, "mentor-bridge.cjs"), "//")
	if got := browser.FindBridgeScript(); got != filepath.Join(exeDir, "mentor-bridge.cjs") {
		t.Errorf("next to the binary = %q", got)
	}

	e2 := hosttest.New(t)
	browser.EmbeddedMentorBridge = nil
	e2.WriteFile(t, filepath.Join(e2.UserDir, "mentor-bridge.cjs"), "//")
	if got := browser.FindBridgeScript(); got != filepath.Join(e2.UserDir, "mentor-bridge.cjs") {
		t.Errorf("user dir = %q", got)
	}

	// With Chrome and node but no script, nothing is discovered.
	e2.InstallFakeBrowser(t)
	_ = os.Remove(filepath.Join(e2.UserDir, "mentor-bridge.cjs"))
	_ = os.Remove(filepath.Join(exeDir, "mentor-bridge.cjs"))
	if browser.DiscoverServer() != nil || browser.DiscoverMentorServer("k") != nil {
		t.Error("no script means no bridge")
	}
}

func clearUserDir(t *testing.T) {
	t.Helper()
	for _, v := range []string{"XDG_CONFIG_HOME", "HOME", "USERPROFILE", "APPDATA", "AXON_HOME"} {
		t.Setenv(v, "")
	}
	if d := config.UserDir(); d != "" {
		t.Skipf("user dir still resolves to %s", d)
	}
}

func fakeExeAt(t *testing.T, path string) {
	t.Helper()
	old := executable
	oldB := browser.Executable
	executable = func() (string, error) { return path, nil }
	browser.Executable = func() (string, error) { return path, nil }
	t.Cleanup(func() { executable = old; browser.Executable = oldB })
}

func TestSmallLeftovers(t *testing.T) {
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

	// update state with no path.
	if !loadUpdateState("").LastCheck.IsZero() {
		t.Error("no path loads nothing")
	}
	saveUpdateState("", updateState{LastCheck: time.Now()})

	// A backup slot that cannot be cleared (a running old copy) gets a unique name; the swap still lands.
	dir := t.TempDir()
	exe := filepath.Join(dir, "axon")
	_ = os.WriteFile(exe, []byte("old"), 0o755)
	_ = os.MkdirAll(filepath.Join(exe+".old", "x"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "cand"), []byte("new"), 0o755)
	if err := atomicSwapBinary(exe, filepath.Join(dir, "cand")); err != nil {
		t.Errorf("blocked backup: %v", err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "new" {
		t.Errorf("exe = %q", b)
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
