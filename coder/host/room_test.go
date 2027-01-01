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
