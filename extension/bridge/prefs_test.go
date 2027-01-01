package bridge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/coder/host"
)

// A setting changed in the editor must not overwrite what another process
// wrote to models.json after the bridge started (mentor:false came back on).
func TestEditorBridgeSaveKeepsOutsidePrefEdits(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	stale := true
	b := &editorBridge{prefs: host.ModelPrefs{Mentor: &stale}}
	path := host.PrefsPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"mentor": false}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := b.command(editorRequest{Type: "set_browser", On: true}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), `"mentor": false`) {
		t.Fatalf("outside edit lost: %s", data)
	}
}
