package records

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestGitSink(t *testing.T) {
	root := t.TempDir()
	bare := filepath.Join(root, "r.git")
	seed := filepath.Join(root, "seed")
	for _, a := range [][]string{
		{"init", "-q", "--bare", "-b", "main", bare},
		{"clone", "-q", bare, seed},
		{"-C", seed, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "init"},
		{"-C", seed, "push", "-q", "origin", "HEAD:main"},
	} {
		if out, err := exec.Command("git", a...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", a, err, out)
		}
	}
	ctx := context.Background()
	a := GitSink{URL: bare, Cache: filepath.Join(root, "a")}
	b := GitSink{URL: bare, Cache: filepath.Join(root, "b")}
	if err := a.Put(ctx, "records/x/1.json", []byte("1")); err != nil {
		t.Fatal(err)
	}
	if err := b.Put(ctx, "records/y/2.json", []byte("2")); err != nil {
		t.Fatal(err)
	}
	got, err := a.List(ctx, "records/")
	if err != nil || len(got) != 2 {
		t.Fatalf("list = %v, %v", got, err)
	}
}

// After the remote's history is wiped (a fresh orphan commit force-pushed), a stale clone must not
// bring the deleted files back with its next write.
func TestGitSinkSurvivesWipedHistory(t *testing.T) {
	root := t.TempDir()
	bare := filepath.Join(root, "r.git")
	seed := filepath.Join(root, "seed")
	run := func(a ...string) {
		t.Helper()
		if out, err := exec.Command("git", a...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", a, err, out)
		}
	}
	id := []string{"-c", "user.name=t", "-c", "user.email=t@t"}
	run("init", "-q", "--bare", "-b", "main", bare)
	run("clone", "-q", bare, seed)
	run(append(append([]string{"-C", seed}, id...), "commit", "-q", "--allow-empty", "-m", "init")...)
	run("-C", seed, "push", "-q", "origin", "HEAD:main")
	ctx := context.Background()
	s := GitSink{URL: bare, Cache: filepath.Join(root, "s")}
	if err := s.Put(ctx, "old/1.json", []byte("1")); err != nil {
		t.Fatal(err)
	}
	run("-C", seed, "checkout", "-q", "--orphan", "fresh")
	run(append(append([]string{"-C", seed}, id...), "commit", "-q", "--allow-empty", "-m", "wipe")...)
	run("-C", seed, "push", "-q", "-f", "origin", "fresh:main")
	if err := s.Put(ctx, "new/2.json", []byte("2")); err != nil {
		t.Fatal(err)
	}
	got, err := s.List(ctx, "")
	if err != nil || len(got) != 1 || got[0] != "new/2.json" {
		t.Fatalf("after wipe list = %v, %v; want only new/2.json", got, err)
	}
}
