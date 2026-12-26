package control

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/state"
	"github.com/atakang7/axon/v2/internal/undo"
)

// writer is an agent that writes what it is told into a.txt. Told to "hang",
// it writes and then works on until it is interrupted.
type writer struct {
	dir   string
	heard chan string
}

func (w *writer) PID() int { return 1 }
func (w *writer) Step(ctx context.Context, p string, _ func(string)) (string, error) {
	word := p[strings.LastIndex(p, " ")+1:]
	_ = os.WriteFile(filepath.Join(w.dir, "a.txt"), []byte(word), 0o600)
	w.heard <- p
	if word == "hang" {
		<-ctx.Done()
		return "", context.Canceled
	}
	return "Wrote " + word, nil
}
func (w *writer) Configure(ConfigPatch) error { return nil }
func (w *writer) Close() error                { return nil }

// bothWays runs a test as it is here and on a computer without git.
func bothWays(t *testing.T, test func(*testing.T)) {
	t.Run("as here", test)
	t.Run("without git", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		test(t)
	})
}

func TestUndoTakesBackAResult(t *testing.T) { bothWays(t, testUndoTakesBackAResult) }

func testUndoTakesBackAResult(t *testing.T) {
	ctx, dir := context.Background(), t.TempDir()
	w := &writer{dir: dir, heard: make(chan string, 9)}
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

	// Taken back too soon: it comes back as it was, and can be undone again.
	if got, err = m.ReplyCard(ctx, red.ID, CardReply{Action: "redo"}); err != nil || got.Undone {
		t.Fatalf("%+v %v", got, err)
	}
	is("red")
	if _, err := m.ReplyCard(ctx, red.ID, CardReply{Action: "redo"}); !errors.As(err, &no) {
		t.Errorf("brought back twice: %v", err)
	}
	mine := func(s string) {
		if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mine("my own") // what was changed by hand since comes back too
	if _, err := m.ReplyCard(ctx, red.ID, CardReply{Action: "undo_anyway"}); err != nil {
		t.Fatal(err)
	}
	is("blue")
	if _, err := m.ReplyCard(ctx, red.ID, CardReply{Action: "redo"}); err != nil {
		t.Error(err)
	}
	is("my own")
	mine("red")
	if _, err := m.ReplyCard(ctx, red.ID, CardReply{Action: "undo"}); err != nil {
		t.Fatal(err)
	}
	mine("newer")
	if _, err := m.ReplyCard(ctx, red.ID, CardReply{Action: "redo"}); !errors.As(err, &no) || !strings.Contains(no.Text, "bring it back anyway") {
		t.Errorf("bringing it back over newer work: %v", err)
	}
	is("newer")
	mine("blue")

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

func TestWorkCutOffByARestartIsToldAndGoesOn(t *testing.T) {
	bothWays(t, testWorkCutOffByARestartIsToldAndGoesOn)
}

func testWorkCutOffByARestartIsToldAndGoesOn(t *testing.T) {
	ctx, dir, copies := context.Background(), t.TempDir(), t.TempDir()
	saved := t.TempDir()
	// start is Axon starting, on the same computer each time.
	start := func() (*Manager, *writer) {
		disk, err := state.Open(saved)
		if err != nil {
			t.Fatal(err)
		}
		w := &writer{dir: dir, heard: make(chan string, 9)}
		m := NewManager("pc", func(context.Context, SpawnSpec, string) (WorkerHandle, error) { return w, nil })
		if err := m.EnablePersistence(disk); err != nil {
			t.Fatal(err)
		}
		m.KeepCopies(&undo.Store{Dir: copies}, nil)
		m.TellCutOff(nil)
		return m, w
	}
	first, w := start()
	defer first.Stop(ctx, "all")
	a, err := first.Spawn(ctx, SpawnSpec{Name: "shop", Cwd: dir, InitialPrompt: "make it blue, then hang"})
	if err != nil {
		t.Fatal(err)
	}
	<-w.heard // the power goes while it works: nothing else is said to the first one

	second, _ := start()
	list, _ := second.ListCards(ctx, false)
	if len(list) != 1 || !strings.Contains(list[0].Headline, "after one file was changed, while working on: make it blue") || list[0].Question == "" {
		t.Fatalf("the user is told %+v", list)
	}
	third, w := start() // once more, before any answer: it is not said twice
	defer third.Stop(ctx, "all")
	if again, _ := third.ListCards(ctx, false); len(again) != 1 {
		t.Fatalf("told again: %+v", again)
	}
	if _, err := third.ReplyCard(ctx, list[0].ID, CardReply{Text: "yes"}); err != nil {
		t.Fatal(err)
	}
	if got := <-w.heard; !strings.Contains(got, "make it blue, then hang") || !strings.HasSuffix(got, "yes") {
		t.Errorf("%s heard %q", a.ID, got)
	}
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if st, _ := third.Get(ctx, a.ID); st.Status == StatusIdle && st.Unfinished == "" {
			break
		} else if time.Now().After(end) {
			t.Fatalf("it still works: %+v", st)
		}
	}
	if fourth, _ := start(); len(fourth.cards) != 1 {
		t.Errorf("finished work is told as cut off: %+v", fourth.cards)
	}
}

func TestOneYesGoesOnWithEverythingCutOff(t *testing.T) {
	ctx, saved := context.Background(), t.TempDir()
	start := func() (*Manager, map[string]*writer) {
		disk, err := state.Open(saved)
		if err != nil {
			t.Fatal(err)
		}
		ws := map[string]*writer{}
		for _, n := range []string{"shop", "blog", "game"} {
			ws[n] = &writer{dir: t.TempDir(), heard: make(chan string, 9)}
		}
		m := NewManager("pc", func(_ context.Context, s SpawnSpec, _ string) (WorkerHandle, error) { return ws[s.Name], nil })
		if err := m.EnablePersistence(disk); err != nil {
			t.Fatal(err)
		}
		m.TellCutOff(nil)
		return m, ws
	}
	first, ws := start()
	defer first.Stop(ctx, "all")
	for n, w := range ws {
		if _, err := first.Spawn(ctx, SpawnSpec{Name: n, Cwd: w.dir, InitialPrompt: "the " + n + ", then hang"}); err != nil {
			t.Fatal(err)
		}
		<-w.heard
	}

	second, ws := start()
	defer second.Stop(ctx, "all")
	list, _ := second.ListCards(ctx, false)
	var asked []WorkCard
	for _, c := range list {
		if c.Question != "" {
			asked = append(asked, c)
		}
	}
	if len(list) != 3 || len(asked) != 1 || asked[0].Question != "Shall I go on with all 3?" {
		t.Fatalf("the user is told %+v", list)
	}
	if _, err := second.ReplyCard(ctx, asked[0].ID, CardReply{Text: "Yes, go on."}); err != nil {
		t.Fatal(err)
	}
	for n, w := range ws {
		select {
		case got := <-w.heard:
			if !strings.Contains(got, "the "+n+", then hang") {
				t.Errorf("%s heard %q", n, got)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("%s was not told to go on", n)
		}
	}
	if PlainYes("yes, but make it green") || PlainYes("no") || PlainYes("") {
		t.Error("that is not a plain yes")
	}
}

func TestAnUndoThatFailsSaysSoInPlainWords(t *testing.T) {
	bothWays(t, testAnUndoThatFailsSaysSoInPlainWords)
}

func testAnUndoThatFailsSaysSoInPlainWords(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("blue"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := NewManager("pc", nil)
	m.KeepCopies(&undo.Store{Dir: t.TempDir()}, nil)
	// Copies that are gone: git has a long and ugly answer to that.
	_, err := m.undoCard(context.Background(), WorkCard{Cwd: dir, Before: strings.Repeat("a", 40), After: strings.Repeat("b", 40)}, false, time.Time{})
	if err == nil || strings.Contains(err.Error(), "git") || !strings.Contains(err.Error(), "left your files as they are") {
		t.Errorf("the user hears: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(b) != "blue" {
		t.Errorf("the file is now %q", b)
	}
}

// What the user was told is queued is still there after a restart.
func TestQueuedWordsSurviveARestart(t *testing.T) {
	ctx, dir, saved := context.Background(), t.TempDir(), t.TempDir()
	start := func() (*Manager, *writer) {
		disk, err := state.Open(saved)
		if err != nil {
			t.Fatal(err)
		}
		w := &writer{dir: dir, heard: make(chan string, 9)}
		m := NewManager("pc", func(context.Context, SpawnSpec, string) (WorkerHandle, error) { return w, nil })
		if err := m.EnablePersistence(disk); err != nil {
			t.Fatal(err)
		}
		m.TellCutOff(nil)
		return m, w
	}
	first, w := start()
	defer first.Stop(ctx, "all")
	a, err := first.Spawn(ctx, SpawnSpec{Name: "shop", Cwd: dir, InitialPrompt: "make it blue, then hang"})
	if err != nil {
		t.Fatal(err)
	}
	<-w.heard
	for _, more := range []string{"then add a cart", "then write the docs"} {
		if _, err := first.Send(ctx, a.ID, SendRequest{Prompt: more, Mode: ModeQueue}); err != nil {
			t.Fatal(err)
		}
	}
	second, _ := start() // the power went
	third, w := start()  // and once more, before any answer
	defer second.Stop(ctx, "all")
	defer third.Stop(ctx, "all")
	list, _ := third.ListCards(ctx, false)
	if len(list) != 1 {
		t.Fatalf("the user is told %+v", list)
	}
	if told := list[0].Headline + list[0].Summary; !strings.Contains(told, "make it blue, then hang. You also wanted: then add a cart, and 1 more") {
		t.Errorf("what was added is not named: %q", told)
	}
	if _, err := third.ReplyCard(ctx, list[0].ID, CardReply{Text: "yes"}); err != nil {
		t.Fatal(err)
	}
	got := <-w.heard
	blue, cart, docs := strings.Index(got, "make it blue"), strings.Index(got, "then add a cart"), strings.Index(got, "then write the docs")
	if blue < 0 || cart < blue || docs < cart || !strings.HasSuffix(got, "yes") {
		t.Errorf("heard %q", got)
	}
}

// What was not begun yet simply begins: nothing is halfway, so nobody is asked.
func TestWordsNotBegunBeginAfterARestart(t *testing.T) {
	ctx, dir, saved := context.Background(), t.TempDir(), t.TempDir()
	disk, err := state.Open(saved)
	if err != nil {
		t.Fatal(err)
	}
	w := &writer{dir: dir, heard: make(chan string, 9)}
	make1 := func(context.Context, SpawnSpec, string) (WorkerHandle, error) { return w, nil }
	first := NewManager("pc", make1)
	if err := first.EnablePersistence(disk); err != nil {
		t.Fatal(err)
	}
	a, err := first.Spawn(ctx, SpawnSpec{Name: "shop", Cwd: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer first.Stop(ctx, "all")
	fw, _ := first.resolve(a.ID)
	fw.mu.Lock()
	fw.queue = []queuedPrompt{{prompt: "add a cart"}} // the power goes before it is taken up
	fw.mu.Unlock()
	first.persist()

	disk, err = state.Open(saved)
	if err != nil {
		t.Fatal(err)
	}
	second := NewManager("pc", make1)
	if err := second.EnablePersistence(disk); err != nil {
		t.Fatal(err)
	}
	defer second.Stop(ctx, "all")
	second.TellCutOff(nil)
	hears(t, w.heard, "add a cart")
}

func TestUndoWhileTheResultIsBeingChangedFurther(t *testing.T) {
	bothWays(t, testUndoWhileTheResultIsBeingChangedFurther)
}

func testUndoWhileTheResultIsBeingChangedFurther(t *testing.T) {
	ctx, dir := context.Background(), t.TempDir()
	w := &writer{dir: dir, heard: make(chan string, 9)}
	m := NewManager("pc", func(context.Context, SpawnSpec, string) (WorkerHandle, error) { return w, nil })
	m.KeepCopies(&undo.Store{Dir: t.TempDir()}, nil)
	m.SetProofHook(func(_ context.Context, _ AgentState, turn Turn) *WorkCard { return &WorkCard{Headline: turn.Reply} })
	defer m.Stop(ctx, "all")
	is := func(want string) {
		t.Helper()
		if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(b) != want {
			t.Fatalf("the file says %q, want %q", b, want)
		}
	}
	first := func() WorkCard {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if list, _ := m.ListCards(ctx, true); len(list) == 1 {
				if a, _ := m.Get(ctx, list[0].AgentID); a.Status == StatusIdle {
					return list[0]
				}
			}
		}
		t.Fatal("no result")
		return WorkCard{}
	}
	a, err := m.Spawn(ctx, SpawnSpec{Cwd: dir, InitialPrompt: "write blue"})
	if err != nil {
		t.Fatal(err)
	}
	blue := first()
	<-w.heard
	begin := func() {
		t.Helper()
		if _, err := m.ReplyCard(ctx, blue.ID, CardReply{Text: "no, make it hang"}); err != nil {
			t.Fatal(err)
		}
		<-w.heard
		is("hang")
	}

	begin()
	if got, err := m.ReplyCard(ctx, blue.ID, CardReply{Action: "undo"}); err != nil || !got.Undone {
		t.Fatalf("%+v, %v", got, err)
	}
	is("")
	if _, err := m.ReplyCard(ctx, blue.ID, CardReply{Action: "redo"}); err != nil {
		t.Fatal(err)
	}
	is("blue")
	if list, _ := m.ListCards(ctx, false); len(list) != 1 {
		t.Errorf("the user is told of the stop as well: %+v", list)
	}

	// Another wish in the same agent is not what they want gone.
	if _, err := m.Send(ctx, a.ID, SendRequest{Prompt: "something else, hang"}); err != nil {
		t.Fatal(err)
	}
	<-w.heard
	var no *UndoError
	if _, err := m.ReplyCard(ctx, blue.ID, CardReply{Action: "undo"}); !errors.As(err, &no) || !strings.Contains(no.Text, "being worked on") {
		t.Errorf("%v", err)
	}
	// Nor is it once words about the result came on top of it.
	begin()
	if _, err := m.ReplyCard(ctx, blue.ID, CardReply{Action: "undo"}); !errors.As(err, &no) {
		t.Errorf("%v", err)
	}
	is("hang")
}

// The next result is told a moment before its agent is free again. It is no
// work that was stopped, and saying so would be a lie.
func TestUndoJustAsTheNextResultArrives(t *testing.T) {
	bothWays(t, testUndoJustAsTheNextResultArrives)
}

func testUndoJustAsTheNextResultArrives(t *testing.T) {
	ctx, dir := context.Background(), t.TempDir()
	w := &writer{dir: dir, heard: make(chan string, 9)}
	m := NewManager("pc", func(context.Context, SpawnSpec, string) (WorkerHandle, error) { return w, nil })
	m.KeepCopies(&undo.Store{Dir: t.TempDir()}, nil)
	told, free := make(chan struct{}), make(chan struct{})
	m.SetProofHook(func(_ context.Context, _ AgentState, turn Turn) *WorkCard {
		if turn.Reply == "Wrote red" {
			told <- struct{}{}
			<-free
		}
		return &WorkCard{Headline: turn.Reply}
	})
	defer m.Stop(ctx, "all")
	a, err := m.Spawn(ctx, SpawnSpec{Cwd: dir, InitialPrompt: "write blue"})
	if err != nil {
		t.Fatal(err)
	}
	blue := ""
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if st, _ := m.Get(ctx, a.ID); st.Status == StatusIdle {
			if list, _ := m.ListCards(ctx, true); len(list) == 1 {
				blue = list[0].ID
				break
			}
		}
		if time.Now().After(end) {
			t.Fatal("it never got free")
		}
	}
	if _, err := m.ReplyCard(ctx, blue, CardReply{Text: "write red"}); err != nil {
		t.Fatal(err)
	}
	<-told
	time.AfterFunc(100*time.Millisecond, func() { close(free) })
	var no *UndoError
	if _, err := m.ReplyCard(ctx, blue, CardReply{Action: "undo"}); !errors.As(err, &no) || !strings.HasPrefix(no.Text, "Nothing is changed yet") {
		t.Errorf("%v", err)
	}
	if st, _ := m.Get(ctx, a.ID); st.Halted {
		t.Error("finished work counts as broken off")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(b) != "red" {
		t.Errorf("the file says %q", b)
	}
}

// "Undo that" just as the check of the next result comes out well: that result
// is told and stays, so the answer must not claim that anything was taken back.
func TestUndoJustAsTheCheckComesOut(t *testing.T) { bothWays(t, testUndoJustAsTheCheckComesOut) }

func testUndoJustAsTheCheckComesOut(t *testing.T) {
	ctx, dir := context.Background(), t.TempDir()
	w := &writer{dir: dir, heard: make(chan string, 9)}
	m := NewManager("pc", func(context.Context, SpawnSpec, string) (WorkerHandle, error) { return w, nil })
	m.KeepCopies(&undo.Store{Dir: t.TempDir()}, nil)
	m.SetProofHook(func(_ context.Context, _ AgentState, turn Turn) *WorkCard {
		return &WorkCard{Headline: turn.Reply, CycleID: "c"}
	})
	defer m.Stop(ctx, "all")
	idle := func(id string, cards int) (last string) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			if st, _ := m.Get(ctx, id); st.Status == StatusIdle {
				if list, _ := m.ListCards(ctx, false); len(list) == cards {
					return list[0].ID
				}
			}
			if time.Now().After(end) {
				t.Fatal("it never got free")
			}
		}
	}
	a, err := m.Spawn(ctx, SpawnSpec{Cwd: dir, InitialPrompt: "write blue"})
	if err != nil {
		t.Fatal(err)
	}
	blue := idle(a.ID, 1)
	var checking atomic.Bool
	m.SetChecked(nil, func(ctx context.Context, id, _ string) (bool, error) {
		checking.Store(true)
		_, err := m.Send(ctx, id, SendRequest{Prompt: "write red", Round: true, Continues: true})
		return true, err
	}, func(string) bool { return checking.Load() })
	if _, err := m.ReplyCard(ctx, blue, CardReply{Text: "write red"}); err != nil {
		t.Fatal(err)
	}
	idle(a.ID, 2)
	time.AfterFunc(50*time.Millisecond, func() { checking.Store(false) })
	var no *UndoError
	if _, err := m.ReplyCard(ctx, blue, CardReply{Action: "undo"}); !errors.As(err, &no) || !strings.HasPrefix(no.Text, "Nothing is changed yet") {
		t.Errorf("%v", err)
	}
	if st, _ := m.Get(ctx, a.ID); st.Halted {
		t.Error("finished work counts as broken off")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(b) != "red" {
		t.Errorf("the file says %q", b)
	}
}

// The agent also began a git folder, which can't be copied: the rest is still
// taken back, and the user hears what is not.
func TestUndoSaysWhatItCouldNotLookInto(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	ctx, dir := context.Background(), t.TempDir()
	s := &undo.Store{Dir: t.TempDir()}
	m := NewManager("pc", nil)
	m.KeepCopies(s, nil)
	save := func() string {
		t.Helper()
		name, err := s.Save(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		return name
	}
	begin := func(name string) {
		if out, err := exec.Command("git", "init", "-q", filepath.Join(dir, name)).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	first := save()
	_ = os.WriteFile(filepath.Join(dir, "a.txt"), []byte("blue"), 0o600)
	begin("shop")
	second := save()
	got, err := m.undoCard(ctx, WorkCard{Cwd: dir, Before: first, After: second}, false, time.Time{})
	if err != nil || !got.Undone || got.UndoneFiles != 1 || got.UndoneBut != "shop" {
		t.Fatalf("%+v, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "a.txt")); err == nil {
		t.Error("the file is still there")
	}
	third := save()
	begin("blog")
	fourth := save()
	if _, err := m.undoCard(ctx, WorkCard{Cwd: dir, Before: third, After: fourth}, false, time.Time{}); err == nil || !strings.Contains(err.Error(), "couldn't look into blog") {
		t.Errorf("the user hears: %v", err)
	}
	// Nor may Axon say that nothing changed.
	var turn Turn
	m.workDir = nil
	m.seeChanges(ctx, AgentState{Cwd: dir, Before: third}, &turn)
	if turn.Known {
		t.Error("it claims to know what changed")
	}
}
