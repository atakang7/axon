package extension

import (
	"bytes"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/coder/browser"
	"github.com/atakang7/axon/v2/coder/config"
)

func TestFindBridgeScriptSyncsEmbedded(t *testing.T) {
	home := t.TempDir()
	for _, v := range []string{"HOME", "USERPROFILE", "APPDATA", "XDG_CONFIG_HOME"} {
		t.Setenv(v, home)
	}
	tmp := config.UserDir()
	if !strings.HasPrefix(tmp, home) {
		t.Fatalf("the test would write to the real config dir %s", tmp)
	}
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AXON_BRIDGE_SCRIPT", "")
	old := browser.EmbeddedMentorBridge
	browser.EmbeddedMentorBridge = MentorBridge
	t.Cleanup(func() { browser.EmbeddedMentorBridge = old })

	dst := filepath.Join(tmp, "mentor-bridge.cjs")
	if err := os.WriteFile(dst, []byte("// stale old bridge"), 0o644); err != nil {
		t.Fatal(err)
	}

	got := browser.FindBridgeScript()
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
	if err := os.WriteFile(custom, []byte("// custom"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AXON_BRIDGE_SCRIPT", custom)
	if got2 := browser.FindBridgeScript(); got2 != custom {
		t.Fatalf("expected custom override %s, got %s", custom, got2)
	}
}
