package axon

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
