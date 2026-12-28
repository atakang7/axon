package recall

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAProjectTellsWhatItIs(t *testing.T) {
	web := filepath.Join(t.TempDir(), "web")
	os.MkdirAll(filepath.Join(web, ".git"), 0o755)
	os.WriteFile(filepath.Join(web, ".git", "HEAD"), []byte("ref: refs/heads/dark\n"), 0o644)
	os.WriteFile(filepath.Join(web, "go.mod"), []byte("module web\n"), 0o644)
	if p := ProjectAt(web); p.Name != "web" || p.Branch != "dark" || len(p.Stack) != 1 || p.Stack[0] != "go" || p.Updated.IsZero() {
		t.Errorf("%+v", p)
	}
}
