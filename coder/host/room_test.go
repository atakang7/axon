package host

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	axon "github.com/atakang7/axon/v2/runtime"
)

// Carrying one more folder into the room must not put the project outside.
func TestAnotherFolderDoesNotShutTheProjectOut(t *testing.T) {
	if runtime.GOOS != "windows" {
		if _, err := os.Stat("/usr/bin/bwrap"); err != nil && runtime.GOOS == "linux" {
			t.Skip("no bubblewrap")
		}
	}
	for said, can := range map[string]struct{ read, write bool }{
		"": {true, true}, "read": {true, false}, "off": {false, false},
	} {
		wd, other := t.TempDir(), t.TempDir()
		folders := map[string]string{other: "read"}
		if said != "" {
			folders["project"] = said
		}
		room, real, err := openManifestSandbox(&axon.Manifest{Name: "room", Sandbox: &axon.ManifestSandbox{Folders: folders}}, wd)
		if err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(real, "a.txt")
		if r, w := room.AllowPath(file, false) == nil, room.AllowPath(file, true) == nil; r != can.read || w != can.write {
			t.Errorf("project: %q gives read %v write %v, want %+v", said, r, w, can)
		}
		if room.AllowPath(other, false) != nil || room.AllowPath(other, true) == nil {
			t.Errorf("project: %q: the other folder is not read only", said)
		}
		room.Close()
	}
}

// What makes the agent what it is stays as the user left it, and a folder that
// cannot be closed is said so instead of left open.
func TestTheRoomLocksWhatTheAgentIsMadeOf(t *testing.T) {
	wd := t.TempDir()
	be := filepath.Join(wd, "be.md")
	for _, dir := range []string{"private", ".git/hooks"} {
		if err := os.MkdirAll(filepath.Join(wd, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(be, []byte("You are Boxed."), 0o644); err != nil {
		t.Fatal(err)
	}
	room, real, err := openManifestSandbox(&axon.Manifest{Name: "room", Files: []string{be}, Sandbox: &axon.ManifestSandbox{}}, wd)
	if err != nil {
		t.Fatal(err)
	}
	defer room.Close()
	for _, file := range []string{"axon.yaml", "be.md", ".git/hooks/pre-commit", ".git/config"} {
		if room.AllowPath(filepath.Join(real, file), true) == nil {
			t.Errorf("the agent may change %s", file)
		}
	}
	if err := room.AllowPath(filepath.Join(real, "main.go"), true); err != nil {
		t.Errorf("ordinary work is refused: %v", err)
	}
	shut := &axon.ManifestSandbox{Folders: map[string]string{filepath.Join(wd, "private"): "off"}}
	if room, _, err := openManifestSandbox(&axon.Manifest{Name: "room", Sandbox: shut}, wd); err == nil {
		room.Close()
		t.Error("a folder set to off inside an open one was accepted without a word")
	}
}
