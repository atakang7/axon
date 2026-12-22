package control

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/undo"
)

// writer is an agent that writes what it is told into a.txt. Told to "hang",
// it writes and then works on until it is interrupted.
type writer struct {
	dir   string
	heard chan string
	stop  chan struct{}
}

func (w *writer) PID() int { return 1 }
func (w *writer) Step(ctx context.Context, p string, _ func(string)) (string, error) {
	word := p[strings.LastIndex(p, " ")+1:]
	_ = os.WriteFile(filepath.Join(w.dir, "a.txt"), []byte(word), 0o600)
	w.heard <- p
	if word == "hang" {
		select {
		case <-w.stop:
		case <-ctx.Done():
		}
		return "", context.Canceled
	}
	return "Wrote " + word, nil
}
func (w *writer) Interrupt() bool {
	select {
	case w.stop <- struct{}{}:
	default:
	}
	return true
}
func (w *writer) Configure(ConfigPatch) error { return nil }
func (w *writer) Close() error                { return nil }

func TestUndoTakesBackAResult(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	ctx, dir := context.Background(), t.TempDir()
	w := &writer{dir: dir, heard: make(chan string, 9), stop: make(chan struct{})}
	m := NewManager("pc", func(context.Context, SpawnSpec, string) (WorkerHandle, error) { return w, nil })
	m.KeepCopies(&undo.Store{Dir: t.TempDir()}, nil)
	m.SetProofHook(func(_ context.Context, _ AgentState, turn Turn) *WorkCard {
		return &WorkCard{Headline: turn.Reply, DiffStat: turn.DiffStat}
	})
	defer m.Stop(ctx, "all")
	is := func(want string) {
		t.Helper()
		if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(b) != want {
			t.Errorf("the file says %q, want %q", b, want)
		}
	}
	card := func(headline string) WorkCard {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			list, _ := m.ListCards(ctx, false)
			for _, c := range list {
				if strings.Contains(c.Headline, headline) {
					return c
				}
			}
		}
		t.Fatalf("no result %q", headline)
		return WorkCard{}
	}
	idle := func(id string) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if a, _ := m.Get(ctx, id); a.Status == StatusIdle && a.QueueDepth == 0 {
				return
			}
		}
		t.Fatal("it never finished")
	}
	is("")
	a, err := m.Spawn(ctx, SpawnSpec{Cwd: dir, InitialPrompt: "write blue"})
	if err != nil {
		t.Fatal(err)
	}
	blue := card("Wrote blue")
	idle(a.ID)
	if !strings.Contains(blue.DiffStat, "a.txt") {
		t.Errorf("diff %q", blue.DiffStat)
	}
	_, _ = m.Send(ctx, a.ID, SendRequest{Prompt: "write red"})
	red := card("Wrote red")
	idle(a.ID)

	// Blue is no longer on top: taking it back would lose red.
	var no *UndoError
	if _, err := m.ReplyCard(ctx, blue.ID, CardReply{Action: "undo"}); !errors.As(err, &no) || !strings.Contains(no.Text, "a.txt") {
		t.Errorf("undoing below newer work: %v", err)
	}
	is("red")
	got, err := m.ReplyCard(ctx, red.ID, CardReply{Action: "undo"})
	if err != nil || !got.Undone || got.UndoneFiles != 1 {
		t.Fatalf("%+v %v", got, err)
	}
	is("blue")

	// Two rounds of one piece of work go together.
	_, _ = m.Send(ctx, a.ID, SendRequest{Prompt: "write round1"})
	card("Wrote round1")
	idle(a.ID)
	_, _ = m.Send(ctx, a.ID, SendRequest{Prompt: "write round2", Continues: true})
	if _, err := m.ReplyCard(ctx, card("Wrote round2").ID, CardReply{Action: "undo"}); err != nil {
		t.Error(err)
	}
	is("blue")
	idle(a.ID)
	if _, err := m.ReplyCard(ctx, red.ID, CardReply{Action: "undo"}); !errors.As(err, &no) {
		t.Errorf("undone twice: %v", err)
	}
	if _, err := m.ReplyCard(ctx, blue.ID, CardReply{Action: "undo"}); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "a.txt")); err == nil {
		t.Error("the new file is still there")
	}
	for len(w.heard) > 0 {
		<-w.heard
	}

	// The agent is told, and work that was stopped halfway can be undone too.
	_, _ = m.Send(ctx, a.ID, SendRequest{Prompt: "now hang"})
	if p := <-w.heard; !strings.Contains(p, "took back your result") {
		t.Errorf("the agent heard only %q", p)
	}
	if err := m.Interrupt(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	half := card("halfway")
	is("hang")
	idle(a.ID)
	if _, err := m.ReplyCard(ctx, half.ID, CardReply{Action: "undo"}); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "a.txt")); err == nil {
		t.Error("half the work is still there")
	}

	// Ended for good in the middle of its work.
	_, _ = m.Send(ctx, a.ID, SendRequest{Prompt: "now hang"})
	<-w.heard
	if err := m.Stop(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	list, _ := m.ListCards(ctx, true)
	if len(list) != 2 || !strings.Contains(list[0].Headline, "halfway") {
		t.Errorf("after stop: %+v", list)
	}
}
