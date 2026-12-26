package undo

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

type folder struct {
	t   *testing.T
	dir string
}

func (f folder) put(name, text string) {
	f.t.Helper()
	at := filepath.Join(f.dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(at, []byte(text), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f folder) rm(name string) {
	f.t.Helper()
	if err := os.RemoveAll(filepath.Join(f.dir, filepath.FromSlash(name))); err != nil {
		f.t.Fatal(err)
	}
}

func (f folder) all() map[string]string {
	out := map[string]string{}
	_ = filepath.WalkDir(f.dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		rel, _ := filepath.Rel(f.dir, p)
		if err == nil && d.IsDir() && rel != "." {
			out[filepath.ToSlash(rel)+"/"] = ""
		} else if err == nil && !d.IsDir() {
			b, _ := os.ReadFile(p)
			out[filepath.ToSlash(rel)] = string(b)
		}
		return nil
	})
	return out
}

// bothWays runs a test with git and as on a computer without it.
func bothWays(t *testing.T, test func(*testing.T)) {
	was := hasGit
	defer func() { hasGit = was }()
	for name, there := range map[string]bool{"git": true, "without git": false} {
		hasGit = func() bool { return there }
		t.Run(name, test)
	}
}

func setup(t *testing.T) (*Store, folder, func() string) {
	t.Helper()
	if hasGit() {
		if _, err := exec.LookPath("git"); err != nil {
			t.Skip("no git")
		}
	}
	s, f := &Store{Dir: t.TempDir()}, folder{t, t.TempDir()}
	return s, f, func() string {
		t.Helper()
		p, err := s.Save(context.Background(), f.dir)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
}

func TestUndoBringsBackExactlyWhatWasThere(t *testing.T) {
	bothWays(t, testUndoBringsBackExactlyWhatWasThere)
}

func testUndoBringsBackExactlyWhatWasThere(t *testing.T) {
	ctx := context.Background()
	s, f, save := setup(t)
	f.put("a.txt", "one\r\ntwo\n") // line ends stay as they are
	f.put(".gitattributes", "* text=auto eol=lf\n")
	f.put("gone/deep/b.txt", "b")
	odd := "ünï [x] *.md"
	if runtime.GOOS == "windows" {
		odd = "ünï [x] !.md" // no stars in names there
	}
	f.put(odd, "odd name")
	f.put("was-file", "f")
	f.put("same.txt", "same")
	was := f.all()
	before := save()

	f.put("a.txt", "changed")
	f.rm("gone")
	f.put("new/deep/c.txt", "c")
	f.put(odd, "other")
	f.rm("was-file")
	f.put("was-file/now-folder.txt", "x")
	after := save()

	files, err := s.Changed(ctx, f.dir, before, after)
	if err != nil || len(files) != 6 {
		t.Fatalf("changed %q %v", files, err)
	}
	f.put("mine.txt", "written by the user meanwhile")
	stat, patch, err := s.Diff(ctx, f.dir, before, after)
	if err != nil || !strings.Contains(stat, "a.txt") || !strings.Contains(patch, "+changed") {
		t.Errorf("diff %q %q %v", stat, patch, err)
	}
	if _, err := s.Undo(ctx, f.dir, before, after, false); err != nil {
		t.Fatal(err)
	}
	was["mine.txt"] = "written by the user meanwhile"
	if got := f.all(); !reflect.DeepEqual(got, was) {
		t.Errorf("after undo:\n%v\nwant\n%v", got, was)
	}
	// And the undo can be undone.
	if _, err := s.Undo(ctx, f.dir, after, before, false); err != nil {
		t.Fatal(err)
	}
	if got := f.all()["a.txt"]; got != "changed" {
		t.Errorf("redo gave %q", got)
	}
}

func TestLaterWorkOnTheSameFileIsNotLost(t *testing.T) {
	bothWays(t, testLaterWorkOnTheSameFileIsNotLost)
}

func testLaterWorkOnTheSameFileIsNotLost(t *testing.T) {
	ctx := context.Background()
	s, f, save := setup(t)
	f.put("a", "1")
	f.put("b", "1")
	before := save()
	f.put("a", "2")
	f.put("b", "2")
	after := save()
	f.put("b", "the user's own")
	_, err := s.Undo(ctx, f.dir, before, after, false)
	var since *ChangedSinceError
	if !errors.As(err, &since) || !reflect.DeepEqual(since.Files, []string{"b"}) {
		t.Fatalf("got %v", err)
	}
	if got := f.all(); got["a"] != "2" || got["b"] != "the user's own" {
		t.Errorf("it touched something: %v", got)
	}
	if _, err := s.Undo(ctx, f.dir, before, after, true); err != nil {
		t.Fatal(err)
	}
	if got := f.all(); got["a"] != "1" || got["b"] != "1" {
		t.Errorf("anyway gave %v", got)
	}
}

func TestTheUsersRepositoryIsLeftAlone(t *testing.T) { bothWays(t, testTheUsersRepositoryIsLeftAlone) }

func testTheUsersRepositoryIsLeftAlone(t *testing.T) {
	ctx := context.Background()
	s, f, save := setup(t)
	git := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-c", "user.name=u", "-c", "user.email=u@example.com"}, args...)...)
		cmd.Dir = f.dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
		return string(out)
	}
	git("init", "-q")
	f.put(".gitignore", "secret.env\n")
	f.put("secret.env", "KEY=1")
	f.put("a", "1")
	git("add", "-A")
	git("commit", "-qm", "first")
	f.put("staged", "s")
	git("add", "staged")
	state := func() string {
		return git("status", "--porcelain") + git("log", "--oneline", "--all") + git("count-objects")
	}
	was := state()
	before := save()
	f.put("a", "2")
	f.put("secret.env", "KEY=2")
	git("commit", "-qam", "by the agent")
	after := save()
	if files, _ := s.Changed(ctx, f.dir, before, after); !reflect.DeepEqual(files, []string{"a"}) {
		t.Errorf("changed %q", files)
	}
	if _, err := s.Undo(ctx, f.dir, before, after, false); err != nil {
		t.Fatal(err)
	}
	if got := f.all(); got["a"] != "1" || got["secret.env"] != "KEY=2" {
		t.Errorf("after undo %v", got)
	}
	if was == state() {
		t.Error("this test cannot see a commit")
	}
	if n := strings.Count(git("log", "--oneline", "--all"), "\n"); n != 2 {
		t.Errorf("%d commits", n)
	}
}

func TestWhatIsNotAProjectIsNotCopied(t *testing.T) { bothWays(t, testWhatIsNotAProjectIsNotCopied) }

func testWhatIsNotAProjectIsNotCopied(t *testing.T) {
	s, f, _ := setup(t)
	s.Not = []string{filepath.Join(f.dir, "projects")}
	f.put("projects/x/a", "1")
	for dir, want := range map[string]bool{f.dir: false, s.Not[0]: false, filepath.Join(s.Not[0], "x"): true, filepath.Join(f.dir, "none"): false} {
		if _, err := s.Save(context.Background(), dir); (err == nil) != want {
			t.Errorf("%s: %v", dir, err)
		}
	}
	f.put(".git/HEAD", "ref: refs/heads/main") // Axon was started inside the project
	if _, err := s.Save(context.Background(), f.dir); err != nil {
		t.Errorf("a repository: %v", err)
	}
	home, _ := os.UserHomeDir()
	if _, err := s.Save(context.Background(), home); !errors.Is(err, ErrTooBig) {
		t.Errorf("home: %v", err)
	}
	was := maxFiles
	maxFiles = 2
	defer func() { maxFiles = was }()
	big := folder{t, t.TempDir()}
	for _, n := range []string{"a", "b", "c"} {
		big.put(n, n)
		big.put("node_modules/"+n, n)
	}
	if _, err := s.Save(context.Background(), big.dir); !errors.Is(err, ErrTooBig) {
		t.Errorf("big: %v", err)
	}
}

// Another program holds the files for a moment, which on Windows is enough to
// keep them from being changed.
func TestAFileInUseForAMomentIsStillTakenBack(t *testing.T) {
	bothWays(t, testAFileInUseForAMomentIsStillTakenBack)
}

func testAFileInUseForAMomentIsStillTakenBack(t *testing.T) {
	ctx := context.Background()
	s, f, save := setup(t)
	f.put("a.txt", "one")
	before := save()
	f.put("a.txt", "two")
	f.put("new.txt", "new")
	after := save()
	for _, name := range []string{"a.txt", "new.txt"} {
		held, err := os.Open(filepath.Join(f.dir, name))
		if err != nil {
			t.Fatal(err)
		}
		time.AfterFunc(time.Second, func() { _ = held.Close() })
	}
	if _, err := s.Undo(ctx, f.dir, before, after, false); err != nil {
		t.Fatal(err)
	}
	if got := f.all(); len(got) != 1 || got["a.txt"] != "one" {
		t.Errorf("%v", got)
	}

	// The same where only a folder with something in it can't be removed.
	f.put("new.txt/in it", "")
	time.AfterFunc(300*time.Millisecond, func() { _ = os.Remove(filepath.Join(f.dir, "new.txt", "in it")) })
	r, err := s.open(ctx, f.dir, before)
	if err != nil {
		t.Fatal(err)
	}
	defer r.lock.Unlock()
	if err := r.put(ctx, before, []string{"new.txt"}); err != nil {
		t.Error(err)
	}
}

// One thing that can't be read must not cost the undo of everything else, and
// is never touched. A new git folder without a commit is such a thing on every
// system.
func TestWhatCannotBeReadDoesNotCostTheRest(t *testing.T) {
	bothWays(t, testWhatCannotBeReadDoesNotCostTheRest)
}

func testWhatCannotBeReadDoesNotCostTheRest(t *testing.T) {
	ctx := context.Background()
	s, f, save := setup(t)
	repo := func(name string) {
		if out, err := exec.Command("git", "init", "-q", filepath.Join(f.dir, name)).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		f.put(name+"/its.txt", "the user's")
	}
	f.put("a.txt", "one")
	repo("old")
	before := save()
	f.put("a.txt", "two")
	repo("made now")
	f.rm("old/.git") // now it can be read, but it isn't new
	after := save()

	if files, err := s.Changed(ctx, f.dir, before, after); err != nil || !reflect.DeepEqual(files, []string{"a.txt"}) {
		t.Fatalf("%v, %v", files, err)
	}
	if stat, patch, err := s.Diff(ctx, f.dir, before, after); err != nil || strings.Contains(stat+patch, "its.txt") || !strings.Contains(patch, "+two") {
		t.Errorf("%v\n%s\n%s", err, stat, patch)
	}
	if got := s.Unseen(ctx, f.dir, before, after); !reflect.DeepEqual(got, []string{"made now", "old"}) {
		t.Errorf("unseen: %q", got)
	}
	if got := s.Unseen(ctx, f.dir, after, save()); len(got) != 0 {
		t.Errorf("unseen without a change: %q", got)
	}
	if files, err := s.Undo(ctx, f.dir, before, after, false); err != nil || len(files) != 1 {
		t.Fatalf("%v, %v", files, err)
	}
	got := f.all()
	if got["a.txt"] != "one" || got["old/its.txt"] != "the user's" || got["made now/its.txt"] != "the user's" {
		t.Errorf("%v", got)
	}
}

// What is to be taken back can't be read just now, so it may hold newer work.
func TestNewerWorkIsNotThrownAwayUnseen(t *testing.T) {
	bothWays(t, testNewerWorkIsNotThrownAwayUnseen)
}

func testNewerWorkIsNotThrownAwayUnseen(t *testing.T) {
	ctx := context.Background()
	s, f, save := setup(t)
	f.put("a.txt", "one")
	f.put("locked.db", "always in use")
	free := unreadable(t, filepath.Join(f.dir, "locked.db"))
	before := save()
	f.put("a.txt", "two")
	after := save()
	f.put("a.txt", "newer")
	letGo := unreadable(t, filepath.Join(f.dir, "a.txt"))
	if _, err := s.Undo(ctx, f.dir, before, after, true); err == nil {
		t.Error("newer work was thrown away unseen")
	}
	letGo()
	if got := f.all()["a.txt"]; got != "newer" {
		t.Errorf("%q", got)
	}
	f.put("a.txt", "two")
	if _, err := s.Undo(ctx, f.dir, before, after, false); err != nil {
		t.Error(err)
	}
	free()
	if got := f.all(); got["a.txt"] != "one" || got["locked.db"] != "always in use" {
		t.Errorf("%v", got)
	}
}
