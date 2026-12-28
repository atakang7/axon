package axon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func talker(t *testing.T, path string, answers ...string) *Agent {
	t.Helper()
	t.Setenv("AXON_SESSION_PATH", path)
	var replies []scriptedReply
	for _, s := range answers {
		replies = append(replies, scriptedReply{msg: finalMsg(s)})
	}
	a, err := New(Config{Model: newQueueModel(replies...), SystemPrompt: "you are a test agent", ExcludeBuiltins: allBuiltins})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func asks(t *testing.T, a *Agent, text string) {
	t.Helper()
	if _, err := a.Step(context.Background(), text); err != nil {
		t.Fatal(err)
	}
}

func holds(t *testing.T, path, want string) {
	t.Helper()
	if b, err := os.ReadFile(path); err != nil || !strings.Contains(string(b), want) {
		t.Fatalf("%s does not hold %q: %v", filepath.Base(path), want, err)
	}
}

// Opening another chat must not cost the one that could not be saved.
func TestATalkLeftUnsavedIsStillThere(t *testing.T) {
	dir := t.TempDir()
	one, two := filepath.Join(dir, "one", "s.json"), filepath.Join(dir, "two", "s.json")
	a := talker(t, one, "first", "second", "third")
	if err := os.RemoveAll(filepath.Dir(one)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Dir(one), []byte("in the way"), 0o600); err != nil {
		t.Fatal(err)
	}
	asks(t, a, "the plum tree")
	for _, to := range []string{two, one} {
		if err := a.SwitchSession(to); err != nil {
			t.Fatal(err)
		}
	}
	asks(t, a, "go on") // back in it, with all that was said
	if n := a.Session().Turn; n != 2 {
		t.Fatalf("the talk came back at turn %d", n)
	}
	if err := a.SwitchSession(two); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Dir(one)); err != nil {
		t.Fatal(err)
	}
	asks(t, a, "something else")
	holds(t, one, "the plum tree")
	holds(t, one, "second")
	holds(t, two, "third")
}

// A new task must not be written over a talk that can't be moved aside.
func TestANewTaskLeavesATalkThatCannotBeMoved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.json")
	a := talker(t, path, "first", "second")
	asks(t, a, "the plum tree")
	// Its place is taken by a folder, which no file replaces.
	if err := os.MkdirAll(strings.TrimSuffix(path, ".json")+"-"+a.Session().ID+".json", 0o700); err != nil {
		t.Fatal(err)
	}
	a.StartFresh()
	asks(t, a, "something else")
	holds(t, path, "the plum tree")
	if a.SessionPath() == path {
		t.Fatal("the new task is in the old talk's file")
	}
	holds(t, a.SessionPath(), "second")
}

func TestALateNameStaysWithItsTalk(t *testing.T) {
	dir := t.TempDir()
	a := talker(t, filepath.Join(dir, "one.json"), "first", "second")
	asks(t, a, "the plum tree")
	late := make(chan string, 1)
	late <- "Plum tree"
	a.titleCh = late
	if err := a.SwitchSession(filepath.Join(dir, "two.json")); err != nil {
		t.Fatal(err)
	}
	asks(t, a, "something else")
	if got := a.Session().Title; got == "Plum tree" {
		t.Fatal("the new talk got the old one's name")
	}
}
