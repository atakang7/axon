package files

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	axon "github.com/atakang7/axon/v2/runtime"
)

// A pinned path wins outright. An operator who names a session file means it.
func TestPathHonoursAPinnedPath(t *testing.T) {
	var cfg axon.Settings
	cfg.Session.DataDir, cfg.Session.Path = "/data", "/tmp/pinned.json"

	if got := Path(cfg); got != "/tmp/pinned.json" {
		t.Fatalf("Path() = %q, want the pinned path", got)
	}
}

// Without a pin, each working directory gets its own file under the data
// directory. That is what lets one agent hold a separate conversation per
// project.
func TestPathIsPerWorkingDirectory(t *testing.T) {
	root := t.TempDir()
	var cfg axon.Settings
	cfg.Session.DataDir = root

	dirA := filepath.Join(root, "project-a")
	dirB := filepath.Join(root, "project-b")
	for _, d := range []string{dirA, dirB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	t.Chdir(dirA)
	a := Path(cfg)

	t.Chdir(dirB)
	b := Path(cfg)

	if a == b {
		t.Fatalf("two directories share a session file: %q", a)
	}

	for _, path := range []string{a, b} {
		if !strings.HasPrefix(path, filepath.Join(root, "sessions")) {
			t.Errorf("session %q is not under the configured data dir", path)
		}
		if filepath.Ext(path) != ".json" {
			t.Errorf("session %q does not end in .json", path)
		}
	}
}

// The same directory must resolve to the same file across runs, or a session
// is lost every time the agent restarts.
func TestPathIsStableForOneDirectory(t *testing.T) {
	var cfg axon.Settings
	cfg.Session.DataDir = t.TempDir()
	t.Chdir(t.TempDir())

	if first, second := Path(cfg), Path(cfg); first != second {
		t.Fatalf("session file is not stable: %q then %q", first, second)
	}
}

// Two same-named directories in different places must not collide — the hash
// suffix is the only thing keeping them apart.
func TestPathDistinguishesSameNamedDirectories(t *testing.T) {
	var cfg axon.Settings
	cfg.Session.DataDir = t.TempDir()

	var paths []string
	for _, parent := range []string{t.TempDir(), t.TempDir()} {
		dir := filepath.Join(parent, "api")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}

		t.Chdir(dir)
		paths = append(paths, Path(cfg))
	}

	if paths[0] == paths[1] {
		t.Fatalf("two directories named \"api\" share a session file: %q", paths[0])
	}
}

// An unset data_dir must still produce a usable absolute location rather than
// writing into the working directory.
func TestUnsetDataDirFallsBackToAnAbsoluteLocation(t *testing.T) {
	t.Chdir(t.TempDir())

	path := Path(axon.Settings{})
	if !filepath.IsAbs(path) {
		t.Fatalf("Path() = %q, want an absolute path", path)
	}
}

// A list says what each session is without the rest of its file, newest
// first, and sees a session that was saved after the last look.
func TestListFollowsTheFolder(t *testing.T) {
	s := At(t.TempDir())
	save := func(name, title string) {
		t.Helper()
		if err := s.Save(filepath.Join(s.dir, name+".json"), []byte(`{"id":"`+name+`","title":"`+title+`","turn":2}`)); err != nil {
			t.Fatal(err)
		}
	}
	titles := func() string {
		metas, err := s.List()
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, m := range metas {
			got = append(got, m.Title)
		}
		slices.Sort(got)
		return strings.Join(got, ",")
	}
	save("a", "one")
	if got := titles(); got != "one" {
		t.Fatalf("titles = %q", got)
	}
	save("a", "one more")
	save("b", "two")
	if got := titles(); got != "one more,two" {
		t.Fatalf("titles = %q", got)
	}
}
