package undo

import (
	"context"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

func without(t *testing.T) {
	t.Helper()
	was := hasGit
	hasGit = func() bool { return false }
	t.Cleanup(func() { hasGit = was })
}

// git itself is the judge of what .gitignore means.
func TestTheSameFilesAreLeftOutAsByGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	f := folder{t, t.TempDir()}
	f.put(".gitignore", "# note\n*.log\n!keep.log\n/top\nbuild/\ndocs/**/x.txt\nsp ace  \n[ab]?.c\n[!z]z.d\n\\#odd\nfoo/*\n!foo/ok\ndeep/**\n**/any/where\n\\!bang\nü*.t\n")
	f.put("sub/.gitignore", "*.tmp\n!a.log\n/only\n")
	for _, n := range []string{
		"a.log", "keep.log", "top", "sub/top", "build/x", "sub/build/y", "src/build", "docs/x.txt", "docs/a/b/x.txt",
		"sp ace", "ab.c", "cb.c", "az.d", "zz.d", "#odd", "foo/no", "foo/ok", "deep/a/b", "q/any/where", "any/where", "!bang",
		"übel.t", "x.tmp", "sub/x.tmp", "sub/a.log", "sub/b.log", "sub/only", "sub/in/only", "sub/in/x.tmp", "README",
	} {
		f.put(n, n)
	}
	git := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-c", "core.excludesFile=", "-c", "core.ignoreCase=false"}, args...)...)
		cmd.Dir = f.dir
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	git("init", "-q")
	want := strings.Split(strings.TrimSuffix(git("ls-files", "-z", "-o", "--exclude-standard"), "\x00"), "\x00")
	files, _, err := (&repo{dir: f.dir}).walk(context.Background(), &plainIndex{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for n := range files {
		got = append(got, n)
	}
	sort.Strings(got)
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

// git must be able to apply what the diff says, and arrive at the same file.
func TestTheDiffIsTrue(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	text := func() string {
		var b strings.Builder
		for range rand.IntN(40) {
			fmt.Fprintf(&b, "line %d\n", rand.IntN(6))
		}
		s := b.String()
		if rand.IntN(3) == 0 {
			s = strings.TrimSuffix(s, "\n")
		}
		return s
	}
	f := folder{t, t.TempDir()}
	var patch strings.Builder
	want := map[string]string{}
	for i := range 60 {
		n, a, b := fmt.Sprintf("f%d", i), text(), text()
		hunks, _, _ := unified(lines(a), lines(b))
		f.put(n, a)
		if want[n] = b; hunks != "" {
			fmt.Fprintf(&patch, "--- a/%s\n+++ b/%s\n%s", n, n, hunks)
		}
	}
	cmd := exec.Command("git", "-c", "core.autocrlf=false", "apply", "--unidiff-zero", "--whitespace=nowarn", "-")
	cmd.Dir, cmd.Stdin = f.dir, strings.NewReader(patch.String())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if got := f.all(); !reflect.DeepEqual(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

// A damaged copy is found before a file of the user's is touched, and the next
// copy is whole again.
func TestADamagedCopyTouchesNothing(t *testing.T) {
	without(t)
	ctx := context.Background()
	s, f, save := setup(t)
	f.put("a", "first a")
	f.put("b", "first b")
	before := save()
	f.put("a", "second a")
	f.put("b", "second b")
	f.put("c", "new")
	after := save()
	r, err := s.open(ctx, f.dir, before)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := r.tree(before)
	r.lock.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.blob(tree["b"].Hash), []byte("rubbish"), 0o600); err != nil {
		t.Fatal(err)
	}
	was := f.all()
	if _, err := s.Undo(ctx, f.dir, before, after, false); err == nil {
		t.Error("a damaged copy was put back")
	}
	if got := f.all(); !reflect.DeepEqual(got, was) {
		t.Errorf("%v", got)
	}
	f.put("b", "first b")
	again := save()
	f.put("b", "third")
	if _, err := s.Undo(ctx, f.dir, again, save(), false); err != nil || f.all()["b"] != "first b" {
		t.Errorf("%v %v", err, f.all())
	}
}

// A git installed later doesn't cost the undo of work begun without it, and
// old copies go while newer ones stay whole.
func TestCopiesOutliveAnInstalledGitAndOldOnesGo(t *testing.T) {
	without(t)
	ctx := context.Background()
	s, f, save := setup(t)
	f.put("a", "oldest")
	oldest := save()
	f.put("a", "one")
	before := save()
	f.put("a", "two")
	hasGit = func() bool { return true }
	after := save()
	if !strings.HasPrefix(after, plainMark) {
		t.Fatalf("%s", after)
	}
	r, err := s.open(ctx, f.dir, before)
	if err != nil {
		t.Fatal(err)
	}
	r.lock.Unlock()
	long := time.Now().Add(-keepFor - time.Hour)
	yesterday := time.Now().Add(-25 * time.Hour)
	_ = os.Chtimes(r.list(oldest), long, long)
	_ = os.Chtimes(filepath.Join(r.store, "ready"), yesterday, yesterday)
	save()
	if _, err := s.Undo(ctx, f.dir, before, after, false); err != nil || f.all()["a"] != "one" {
		t.Errorf("%v %v", err, f.all())
	}
	blobs := 0
	_ = filepath.WalkDir(filepath.Join(r.store, "blobs"), func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			blobs++
		}
		return nil
	})
	if _, err := r.tree(oldest); err == nil || blobs != 2 {
		t.Errorf("the old copy stayed: %v, %d contents", err, blobs)
	}
}

// A folder too large for one try is copied over the next ones.
func TestALargeFolderIsCopiedInTheEnd(t *testing.T) {
	without(t)
	s, f, save := setup(t)
	for i := range 400 {
		f.put(fmt.Sprintf("f%d", i), fmt.Sprintf("text %d", i))
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { // as soon as it is under way
		for ctx.Err() == nil {
			if some, _ := filepath.Glob(filepath.Join(s.Dir, "*.plain", "blobs", "*", "*")); len(some) > 5 {
				cancel()
			}
		}
	}()
	if _, err := s.Save(ctx, f.dir); err == nil {
		t.Skip("it was done before it could be stopped")
	}
	at, _ := filepath.Glob(filepath.Join(s.Dir, "*.plain", "index"))
	if len(at) != 1 {
		t.Fatal("it starts all over the next time")
	}
	before := save()
	f.rm("f7")
	if _, err := s.Undo(context.Background(), f.dir, before, save(), false); err != nil || len(f.all()) != 400 {
		t.Errorf("%v, %d files", err, len(f.all()))
	}
}
