package chrome

import (
	"bytes"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The test binary stands in for `axon chrome` when asked.
func TestMain(m *testing.M) {
	if os.Getenv("AXON_TEST_CHROME") == "1" {
		if err := Run(os.Args[1:]); err != nil {
			os.Stderr.WriteString(err.Error())
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func tempHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	for _, v := range []string{"HOME", "USERPROFILE", "APPDATA", "XDG_CONFIG_HOME"} {
		t.Setenv(v, home)
	}
	t.Setenv("AXON_BRIDGE_SCRIPT", "")
	dir := userDir()
	if !strings.HasPrefix(dir, home) {
		t.Fatalf("the test would write to the real config dir %s", dir)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFindBridgeScriptSyncsEmbedded(t *testing.T) {
	tmp := tempHome(t)
	write(t, filepath.Join(tmp, bridgeEntry), "// stale old bridge")

	got := findScript()
	if got == "" {
		t.Fatal("no bridge script")
	}
	installed := 0
	err := fs.WalkDir(MentorBridge, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		want, err := fs.ReadFile(MentorBridge, name)
		if err != nil {
			return err
		}
		have, err := os.ReadFile(filepath.Join(tmp, filepath.FromSlash(name)))
		if err != nil {
			return err
		}
		if !bytes.Equal(have, want) {
			t.Errorf("%s is not the embedded copy", name)
		}
		installed++
		return nil
	})
	if err != nil || installed < 2 {
		t.Fatalf("installed %d bridge files: %v", installed, err)
	}
	if node, err := exec.LookPath("node"); err == nil {
		if out, err := exec.Command(node, "-e", "require(process.argv[1])", got).CombinedOutput(); err != nil {
			t.Fatalf("the installed bridge does not load: %v\n%s", err, out)
		}
	}

	// Verify explicit AXON_BRIDGE_SCRIPT override wins when set.
	custom := filepath.Join(tmp, "custom-bridge.cjs")
	write(t, custom, "// custom")
	t.Setenv("AXON_BRIDGE_SCRIPT", custom)
	if got2 := findScript(); got2 != custom {
		t.Fatalf("expected custom override %s, got %s", custom, got2)
	}
}

func TestFindBridgeScriptFallbacks(t *testing.T) {
	dir := tempHome(t)
	oldBridge, oldExe := bridge, executable
	bridge = nil
	exeDir := t.TempDir()
	executable = func() (string, error) { return filepath.Join(exeDir, "axon"), nil }
	t.Cleanup(func() { bridge, executable = oldBridge, oldExe })

	if got := findScript(); got != "" {
		t.Errorf("nothing installed must find nothing, got %q", got)
	}
	beside := filepath.Join(exeDir, bridgeEntry)
	write(t, beside, "//")
	if got := findScript(); got != beside {
		t.Errorf("next to the binary = %q", got)
	}
	write(t, filepath.Join(dir, bridgeEntry), "//")
	if got := findScript(); got != filepath.Join(dir, bridgeEntry) {
		t.Errorf("user dir = %q", got)
	}
}

func TestRunPassesPipesToNode(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("no node")
	}
	dir := tempHome(t)
	script := filepath.Join(dir, "echo.cjs")
	write(t, script, `process.stdin.on("data", (d) => process.stdout.write(process.argv[2] + " " + d)).on("end", () => process.exit(3));`)
	t.Setenv("AXON_BRIDGE_SCRIPT", script)
	t.Setenv("AXON_TEST_CHROME", "1")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self, "-mode", "mentor")
	cmd.Stdin = strings.NewReader("hi")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, io.Discard
	// Node ends when its input does, and this program says it did not end well.
	if err := cmd.Run(); err == nil || out.String() != "--mode=mentor hi" {
		t.Errorf("%q %v", out.String(), err)
	}
	if err := Run([]string{"-mode", "other"}); err == nil {
		t.Error("an unknown mode must fail")
	}
}
