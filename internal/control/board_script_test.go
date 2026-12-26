package control

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// One word declared twice, and the whole page does nothing.
func TestThePageHasAScriptThatRuns(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node to read it with")
	}
	_, script, _ := strings.Cut(string(boardHTML), "<script>")
	script, _, ok := strings.Cut(script, "</script>")
	if !ok {
		t.Fatal("no script in the page")
	}
	file := filepath.Join(t.TempDir(), "page.js")
	if err := os.WriteFile(file, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, "--check", file).CombinedOutput(); err != nil {
		t.Errorf("%v\n%s", err, out)
	}
}
