package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/internal/daemon"
)

func TestEnvFolderIsTheProjectsRoot(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "proj")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(repo, "pkg")
	os.MkdirAll(sub, 0o755)
	if got := envFolder(sub); got != root {
		t.Fatalf("inside a checkout: got %s, want %s", got, root)
	}
	plain := t.TempDir()
	if got := envFolder(plain); got != plain {
		t.Fatalf("outside a checkout: got %s, want %s", got, plain)
	}
}

func TestEnvDeclineIsRemembered(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if _, err := declineEnvHere(); err != nil {
		t.Fatal(err)
	}
	if o := findEnvOffer(t.Context()); len(o.Others) != 0 {
		t.Fatal("offered after decline")
	}
	if got := envCommand("bogus"); !strings.Contains(got, "/env install") {
		t.Fatalf("unknown /env arg should say what works: %q", got)
	}
}

func TestEnvOfferAsksOneQuestion(t *testing.T) {
	o := envOffer{Others: []daemon.Status{{Name: "lab"}, {Name: "box"}}, Folder: "/p"}
	s := o.String()
	for _, want := range []string{"lab, box", "/p", "axon env install", "axon env decline", "/env no"} {
		if !strings.Contains(s, want) {
			t.Fatalf("offer %q lacks %q", s, want)
		}
	}
}
