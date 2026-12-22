package control

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/undo"
)

type busy struct {
	hearing
	goOn chan bool
}

func (b busy) Step(ctx context.Context, said string, _ func(string)) (string, error) {
	b.heard <- said
	select {
	case <-b.goOn:
		return "ok", nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func hears(t *testing.T, heard chan string, want string) {
	t.Helper()
	select {
	case got := <-heard:
		if got != want {
			t.Fatalf("heard %q, want %q", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("nobody heard %q", want)
	}
}

func quiet(t *testing.T, heard chan string) {
	t.Helper()
	select {
	case got := <-heard:
		t.Fatalf("%q was started too early", got)
	case <-time.After(3 * folderLook):
	}
}

// Two wishes for one project are done one after the other, in the order they
// were said. Other projects do not wait, and neither does a change of mind.
func TestOneJobAtATimeInAFolder(t *testing.T) {
	ctx, shop := context.Background(), t.TempDir()
	b := busy{hearing{make(chan string, 9)}, make(chan bool)}
	m := NewManager("pc", func(context.Context, SpawnSpec, string) (WorkerHandle, error) { return b, nil })
	defer m.Stop(ctx, "all")
	spawn := func(name, dir string) AgentState {
		t.Helper()
		st, err := m.Spawn(ctx, SpawnSpec{Name: name, Cwd: dir, InitialPrompt: name})
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	spawn("one", shop)
	hears(t, b.heard, "one")
	two := spawn("two", filepath.Join(shop, "."))
	if !strings.Contains(two.CurrentStep, "waiting for one") {
		t.Errorf("the user is not told that it waits: %q", two.CurrentStep)
	}
	quiet(t, b.heard)
	three := spawn("three", shop)
	spawn("elsewhere", t.TempDir())
	hears(t, b.heard, "elsewhere")

	// What waits can be changed and called off like anything else.
	if _, err := m.Send(ctx, two.ID, SendRequest{Prompt: "two, but blue", Mode: ModeSteer}); err != nil {
		t.Fatal(err)
	}
	quiet(t, b.heard)
	four := spawn("four", shop)
	if err := m.Interrupt(ctx, three.ID); err != nil {
		t.Fatal(err)
	}
	quiet(t, b.heard)
	close(b.goOn)
	hears(t, b.heard, "two, but blue")
	hears(t, b.heard, "four")
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if st, _ := m.Get(ctx, four.ID); st.Status == StatusIdle {
			break
		} else if time.Now().After(end) {
			t.Fatalf("%+v", st)
		}
	}
	quiet(t, b.heard) // "three" was called off
}

// Whoever checks work gets into the folder, and nobody else does until the
// checked work has ended. A folder that holds many things is nobody's.
func TestCheckedWorkKeepsTheFolderToItsEnd(t *testing.T) {
	ctx, shop, all := context.Background(), t.TempDir(), t.TempDir()
	b := busy{hearing{make(chan string, 9)}, make(chan bool)}
	m := NewManager("pc", func(context.Context, SpawnSpec, string) (WorkerHandle, error) { return b, nil })
	defer m.Stop(ctx, "all")
	m.KeepCopies(&undo.Store{Dir: t.TempDir(), Not: []string{all}}, nil)
	ended := make(chan bool)
	m.SetChecked(nil, nil, func(string) bool {
		select {
		case <-ended:
			return false
		default:
			return true
		}
	})
	spawn := func(name, dir, checks string) AgentState {
		t.Helper()
		st, err := m.Spawn(ctx, SpawnSpec{Name: name, Cwd: dir, InitialPrompt: name, For: checks})
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	builder := spawn("builder", shop, "")
	hears(t, b.heard, "builder")
	spawn("other", shop, "")
	b.goOn <- true
	quiet(t, b.heard)
	spawn("checker", shop, builder.ID)
	hears(t, b.heard, "checker")
	b.goOn <- true
	quiet(t, b.heard)
	close(ended)
	hears(t, b.heard, "other")

	spawn("here", all, "")
	hears(t, b.heard, "here")
	spawn("there", all, "")
	hears(t, b.heard, "there")
}
