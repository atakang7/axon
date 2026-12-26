package cycle

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/undo"
)

// patientWorker works until it is told to stop.
type patientWorker struct {
	funcWorker
	busy chan string
	role string
}

func (w patientWorker) Step(ctx context.Context, p string, _ func(string)) (string, error) {
	if w.role != RoleVerifier && w.busy == nil {
		return "built", nil
	}
	w.busy <- w.role
	<-ctx.Done()
	return "", ctx.Err()
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for start := time.Now(); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Since(start) > 20*time.Second {
			t.Fatal("never happened: " + what)
		}
	}
}

// One stop ends checked work whole, whoever of the two it reaches and whenever.
func TestOneStopEndsCheckedWork(t *testing.T) {
	for _, during := range []string{"building", "verifying"} {
		for _, target := range []string{"all", "builder", "verifier"} {
			t.Run(during+" "+target, func(t *testing.T) {
				busy := make(chan string, 4)
				mgr := control.NewManager("m", func(_ context.Context, s control.SpawnSpec, _ string) (control.WorkerHandle, error) {
					w := patientWorker{busy: busy, role: s.Role}
					if during == "verifying" && s.Role != RoleVerifier {
						w.busy = nil
					}
					return w, nil
				})
				eng := NewEngine(mgr, nil, mgr)
				eng.pollDur = time.Millisecond
				b, err := eng.Start(context.Background(), control.SpawnSpec{InitialPrompt: "g", Check: &control.Check{}})
				if err != nil {
					t.Fatal(err)
				}
				<-busy
				id := map[string]string{"all": "all", "builder": b.ID, "verifier": eng.List()[0].VerifierAgentID}[target]
				if err := mgr.Stop(context.Background(), id); err != nil {
					t.Fatal(err)
				}
				eventually(t, "stopped", func() bool { return eng.List()[0].Status != StatusRunning })
				if st := eng.List()[0]; st.Status != StatusStopped || st.LastError != "" {
					t.Fatalf("status %s, error %q", st.Status, st.LastError)
				}
				eventually(t, "nobody left", func() bool { l, _ := mgr.List(context.Background()); return len(l) == 0 })
			})
		}
	}
}

// Breaking off either of the two ends checked work too: half of it is never
// checked, or told as finished. The builder stays for the user's next words.
func TestBreakingOffEndsCheckedWork(t *testing.T) {
	for _, during := range []string{"building", "verifying"} {
		for _, target := range []string{"builder", "verifier"} {
			t.Run(during+" "+target, func(t *testing.T) {
				busy := make(chan string, 4)
				mgr := control.NewManager("m", func(_ context.Context, s control.SpawnSpec, _ string) (control.WorkerHandle, error) {
					w := patientWorker{busy: busy, role: s.Role}
					if during == "verifying" && s.Role != RoleVerifier {
						w.busy = nil
					}
					return w, nil
				})
				defer mgr.Stop(context.Background(), "all")
				eng := NewEngine(mgr, nil, mgr)
				eng.pollDur = time.Millisecond
				b, err := eng.Start(context.Background(), control.SpawnSpec{InitialPrompt: "g", Check: &control.Check{}})
				if err != nil {
					t.Fatal(err)
				}
				<-busy
				id := map[string]string{"builder": b.ID, "verifier": eng.List()[0].VerifierAgentID}[target]
				if err := mgr.Interrupt(context.Background(), id); err != nil {
					t.Fatal(err)
				}
				eventually(t, "ended", func() bool { return eng.List()[0].Status != StatusRunning })
				if st := eng.List()[0]; st.Status != StatusStopped || st.LastError != "" {
					t.Fatalf("status %s, error %q", st.Status, st.LastError)
				}
				if cards, _ := mgr.ListCards(context.Background(), false); len(cards) > 0 && cards[0].CycleID != "" {
					t.Fatalf("told as an outcome: %q", cards[0].Headline)
				}
				eventually(t, "only the builder left", func() bool {
					l, _ := mgr.List(context.Background())
					return len(l) == 1 && l[0].ID == b.ID
				})
			})
		}
	}
}

// flakyPlane loses every third look, as a machine on bad Wi-Fi does.
type flakyPlane struct {
	control.ControlPlane
	n atomic.Int32
}

func (f *flakyPlane) Get(ctx context.Context, id string) (control.AgentState, error) {
	if f.n.Add(1)%3 == 1 {
		return control.AgentState{}, errors.New("no route to host")
	}
	return f.ControlPlane.Get(ctx, id)
}

func TestALostLookDoesNotFailTheWork(t *testing.T) {
	mgr := control.NewManager("m", func(context.Context, control.SpawnSpec, string) (control.WorkerHandle, error) {
		return funcWorker(func(string) (string, error) { return "VERDICT: PASS", nil }), nil
	})
	defer mgr.Stop(context.Background(), "all")
	eng := NewEngine(&flakyPlane{ControlPlane: mgr}, nil, mgr)
	eng.pollDur = time.Millisecond
	if _, err := eng.Start(context.Background(), control.SpawnSpec{InitialPrompt: "g", Check: &control.Check{}}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "an end", func() bool { return eng.List()[0].Status != StatusRunning })
	if st := eng.List()[0]; st.Status != StatusPassed {
		t.Fatalf("status %s, error %q", st.Status, st.LastError)
	}
}

// sleepyPlane is reached from a machine that sleeps in the middle of a look: it
// wakes long after, and its network is not there yet.
type sleepyPlane struct {
	control.ControlPlane
	n     atomic.Int32
	sleep time.Duration
}

func (f *sleepyPlane) Get(ctx context.Context, id string) (control.AgentState, error) {
	switch f.n.Add(1) {
	case 2:
		time.Sleep(f.sleep)
		return control.AgentState{}, errors.New("network is unreachable")
	case 3:
		return control.AgentState{}, errors.New("network is unreachable")
	}
	return f.ControlPlane.Get(ctx, id)
}

func TestAClosedLidDoesNotFailTheWork(t *testing.T) {
	mgr := control.NewManager("m", func(context.Context, control.SpawnSpec, string) (control.WorkerHandle, error) {
		return funcWorker(func(string) (string, error) { return "VERDICT: PASS", nil }), nil
	})
	defer mgr.Stop(context.Background(), "all")
	eng := NewEngine(&sleepyPlane{ControlPlane: mgr, sleep: 700 * time.Millisecond}, nil, mgr)
	eng.pollDur, eng.patience = time.Millisecond, 400*time.Millisecond
	if _, err := eng.Start(context.Background(), control.SpawnSpec{InitialPrompt: "g", Check: &control.Check{}}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "an end", func() bool { return eng.List()[0].Status != StatusRunning })
	if st := eng.List()[0]; st.Status != StatusPassed {
		t.Fatalf("status %s, error %q", st.Status, st.LastError)
	}
}

// After a restart nobody waits for the verdict, so the checker goes home.
func TestARestartLeavesNoCheckerBehind(t *testing.T) {
	busy := make(chan string, 4)
	mgr := control.NewManager("m", func(_ context.Context, s control.SpawnSpec, _ string) (control.WorkerHandle, error) {
		return patientWorker{busy: busy, role: s.Role}, nil
	})
	defer mgr.Stop(context.Background(), "all")
	b, _ := mgr.Spawn(context.Background(), control.SpawnSpec{Name: "b"})
	v, _ := mgr.Spawn(context.Background(), control.SpawnSpec{Name: "b check", Role: RoleVerifier, For: b.ID})
	disk := &slowDisk{last: []byte(`[{"id":"cycle-1","status":"running","goal":"make it blue","builder_agent_id":"` + b.ID + `","verifier_agent_id":"` + v.ID + `"}]`)}
	eng := NewEngine(mgr, nil, disk)
	eventually(t, "only the builder left", func() bool {
		l, _ := mgr.List(context.Background())
		return len(l) == 1 && l[0].ID == b.ID
	})
	if st := eng.List()[0]; st.Status != StatusStopped || !strings.Contains(st.Phase, "restart") {
		t.Fatalf("%+v", st)
	}
	mgr.TellCutOff(eng.CutOff())
	mgr.TellCutOff(NewEngine(mgr, nil, disk).CutOff()) // a second restart has nothing new to say
	if cards, _ := mgr.ListCards(context.Background(), true); len(cards) != 1 || !strings.Contains(cards[0].Headline, "working on: make it blue") || cards[0].Question != "Shall I go on?" {
		t.Fatalf("the user is told %+v", cards)
	}
}

// Work that cannot be finished says so, whichever of the two agents broke.
func TestCheckedWorkThatBreaksIsTold(t *testing.T) {
	for role, want := range map[string]string{"": "shop stopped: out of credit", RoleVerifier: "shop is built, but the check could not finish: out of credit"} {
		mgr := control.NewManager("m", func(_ context.Context, s control.SpawnSpec, _ string) (control.WorkerHandle, error) {
			return funcWorker(func(string) (string, error) {
				if s.Role == role {
					return "", errors.New("out of credit")
				}
				return "built", nil
			}), nil
		})
		eng := NewEngine(mgr, nil, &slowDisk{})
		eng.pollDur = time.Millisecond
		if _, err := eng.Start(context.Background(), control.SpawnSpec{Name: "shop", InitialPrompt: "g", Runner: "axon"}); err != nil {
			t.Fatal(err)
		}
		eventually(t, "an end", func() bool { return eng.Running() == 0 })
		cards, _ := mgr.ListCards(context.Background(), true)
		if len(cards) != 1 || cards[0].Kind != control.CardError || cards[0].Headline != want || cards[0].Question != "Shall I try again?" {
			t.Errorf("the user is told %+v", cards)
		}
		_ = mgr.Stop(context.Background(), "all")
	}
}

// When the user chose who builds or checks, and that one cannot go on, a yes
// gives its part to somebody else.
func TestCheckedWorkGoesOnWithAnotherOnAYes(t *testing.T) {
	for role, asks := range map[string]string{"": "Shall Other carry on instead?", RoleVerifier: "Shall Other check it instead?"} {
		mgr := control.NewManager("m", func(_ context.Context, s control.SpawnSpec, _ string) (control.WorkerHandle, error) {
			return funcWorker(func(string) (string, error) {
				switch {
				case s.Role == role && s.Runner == "axon":
					return "", errors.New("out of credit")
				case s.Role == RoleVerifier:
					return "VERDICT: PASS", nil
				}
				return "built", nil
			}), nil
		})
		mgr.SetRunners(func() []string { return []string{"axon", "other"} })
		eng := NewEngine(mgr, nil, &slowDisk{})
		eng.pollDur = time.Millisecond
		mgr.SetChecked(eng.Start, eng.GoOn, eng.Working)
		if _, err := eng.Start(context.Background(), control.SpawnSpec{Name: "shop", InitialPrompt: "g", Runner: "axon", Check: &control.Check{Runner: "axon"}}); err != nil {
			t.Fatal(err)
		}
		eventually(t, "an end", func() bool { return eng.Running() == 0 })
		cards, _ := mgr.ListCards(context.Background(), false)
		if len(cards) == 0 || cards[0].Question != asks {
			t.Fatalf("the user is asked %+v", cards)
		}
		if _, err := mgr.ReplyCard(context.Background(), cards[0].ID, control.CardReply{Text: "yes"}); err != nil {
			t.Fatal(err)
		}
		eventually(t, "a second end", func() bool { return eng.Running() == 0 && eng.List()[0].Status != StatusError })
		if st := eng.List()[0]; st.Status != StatusPassed {
			t.Errorf("%q: %+v", role, st)
		}
		_ = mgr.Stop(context.Background(), "all")
	}
}

// Work that ended before it was right goes on with one yes, and is still
// checked. So is whatever else an answer changes; one that changes nothing is
// only answered.
func TestAnswersToCheckedWorkAreCheckedToo(t *testing.T) {
	for _, c := range []struct {
		end   string // how the first try ends
		reply control.CardReply
		on    string // what the builder is told to go on with
	}{
		{"restart", control.CardReply{Text: "yes"}, "go on"},
		{"restart", control.CardReply{Action: "approve"}, "go on"},
		{"wrong", control.CardReply{Text: "Keep going!"}, "go on"},
		{"broken", control.CardReply{Text: "try again"}, "go on"},
		{"wrong", control.CardReply{Text: "yes, and make a file"}, "make a file"},
		{"right", control.CardReply{Text: "now make a file"}, "make a file"},
		{"wrong", control.CardReply{Text: "leave it as it is"}, ""},
		{"wrong", control.CardReply{Text: "keep it"}, ""},
		{"right", control.CardReply{Text: "nice, what does it do?"}, ""},
		{"wrong", control.CardReply{Action: "approve"}, ""},
	} {
		t.Run(c.end+" "+c.reply.Text+c.reply.Action, func(t *testing.T) {
			ctx := context.Background()
			var again atomic.Bool // the first try is over
			built := make(chan string, 20)
			dir := t.TempDir()
			mgr := control.NewManager("m", func(_ context.Context, s control.SpawnSpec, _ string) (control.WorkerHandle, error) {
				return funcWorker(func(p string) (string, error) {
					switch {
					case s.Role != RoleVerifier:
						if strings.Contains(p, "make a file") {
							if err := os.WriteFile(filepath.Join(dir, "new"), []byte("x"), 0o600); err != nil {
								t.Error(err)
							}
						}
						built <- p
						return "built", nil
					case again.Load() || c.end == "right":
						return "VERDICT: PASS", nil
					case c.end == "broken":
						return "", errors.New("out of credit")
					}
					return "VERDICT: REVISE\nthe footer is red", nil
				}), nil
			})
			defer mgr.Stop(ctx, "all")
			mgr.KeepCopies(&undo.Store{Dir: t.TempDir()}, nil)
			mgr.SetProofHook(func(_ context.Context, st control.AgentState, turn control.Turn) *control.WorkCard {
				return &control.WorkCard{AgentID: st.ID, Headline: "I say " + turn.Reply}
			})
			b, err := mgr.Spawn(ctx, control.SpawnSpec{Name: "shop", Cwd: dir})
			if err != nil {
				t.Fatal(err)
			}
			disk := &slowDisk{}
			if c.end == "restart" {
				disk.last = []byte(`[{"id":"cycle-1","goal":"make it blue","max_rounds":2,"status":"running","builder_agent_id":"` + b.ID + `","verifier":{"runner":"axon"}}]`)
			}
			eng := NewEngine(mgr, nil, disk)
			eng.pollDur = time.Millisecond
			mgr.SetChecked(eng.Start, eng.GoOn, eng.Working)
			mgr.TellCutOff(eng.CutOff())
			if c.end != "restart" {
				if _, err := mgr.Spawn(ctx, control.SpawnSpec{Name: "shop", Cwd: dir, InitialPrompt: "make it blue", Check: &control.Check{Rounds: 1}}); err != nil {
					t.Fatal(err)
				}
			}
			eventually(t, "the first try ends", func() bool { return eng.Running() == 0 && eng.List()[0].Status != StatusRunning })
			cards, _ := mgr.ListCards(ctx, false)
			cards = shown(cards)
			if len(cards) != 1 {
				t.Fatalf("the user is told %+v", cards)
			}
			ended := eng.List()[0].Status
			for len(built) > 0 {
				<-built
			}
			again.Store(true)
			if _, err := mgr.ReplyCard(ctx, cards[0].ID, c.reply); err != nil {
				t.Fatal(err)
			}
			heard := <-built
			if c.on == "" {
				eventually(t, "the user is answered", func() bool {
					all, _ := mgr.ListCards(ctx, false)
					l := shown(all)
					return len(l) == 2 && l[0].Headline == "I say built" && l[0].Status == control.CardOpen
				})
				// The answer is out a moment before the work is put back as it was.
				eventually(t, "the work stands as before", func() bool {
					st := eng.List()[0]
					return st.Status == ended && st.Goal == "make it blue"
				})
				return
			}
			if !strings.Contains(heard, c.on) {
				t.Errorf("the builder heard %q", heard)
			}
			if !strings.Contains(heard, "Goal: make it blue") || c.end == "wrong" && !strings.Contains(heard, "the footer is red") {
				t.Errorf("the builder heard %q", heard)
			}
			eventually(t, "it is right now", func() bool {
				all, _ := mgr.ListCards(ctx, false)
				l := shown(all)
				return eng.List()[0].Status == StatusPassed && len(l) == 2 && strings.Contains(l[0].Headline, "It's checked.")
			})
			if l := eng.List(); len(l) != 1 {
				t.Errorf("%d works, not one", len(l))
			}
		})
	}
}

// shown is what the user sees of the cards.
func shown(cards []control.WorkCard) []control.WorkCard {
	return slices.DeleteFunc(cards, func(c control.WorkCard) bool { return c.Status == control.CardRound })
}

// Said while the work is being built, and again while it is being checked: the
// builder does it at once, and only all of it together is told as checked.
func TestWhatIsSaidDuringWorkIsPartOfIt(t *testing.T) {
	ctx := context.Background()
	built, checked := make(chan string, 20), make(chan string, 20)
	goOn := make(chan struct{}, 20)
	mgr := control.NewManager("m", func(_ context.Context, s control.SpawnSpec, _ string) (control.WorkerHandle, error) {
		return ctxWorker(func(ctx context.Context, p string) (string, error) {
			to, says := built, "built"
			if s.Role == RoleVerifier {
				to, says = checked, "VERDICT: PASS"
			}
			to <- p
			select {
			case <-goOn:
				return says, nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}), nil
	})
	defer mgr.Stop(ctx, "all")
	eng := NewEngine(mgr, nil, &slowDisk{})
	eng.pollDur = time.Millisecond
	mgr.SetChecked(eng.Start, eng.GoOn, eng.Working)
	b, err := mgr.Spawn(ctx, control.SpawnSpec{Name: "shop", Cwd: t.TempDir(), InitialPrompt: "make it blue", Check: &control.Check{Rounds: 1}})
	if err != nil {
		t.Fatal(err)
	}
	hears := func(c chan string, words ...string) {
		t.Helper()
		select {
		case p := <-c:
			for _, w := range words {
				if !strings.Contains(p, w) {
					t.Errorf("%q is not in %q", w, p)
				}
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("nobody heard %q", words)
		}
	}
	say := func(words string, mode control.SendMode) {
		t.Helper()
		if _, err := mgr.Send(ctx, b.ID, control.SendRequest{Prompt: words, Mode: mode}); err != nil {
			t.Fatal(err)
		}
	}
	hears(built, "make it blue")
	say("and larger", control.ModeSteer)
	hears(built, "and larger", "make it blue")
	goOn <- struct{}{}
	hears(checked, "make it blue", "and larger")
	say("no, green", control.ModeQueue)
	hears(built, "no, green", "and larger")
	goOn <- struct{}{}
	hears(checked, "no, green")
	goOn <- struct{}{}
	eventually(t, "it is over", func() bool { return eng.Running() == 0 })
	st := eng.List()[0]
	all, _ := mgr.ListCards(ctx, false)
	if l := shown(all); st.Status != StatusPassed || st.More != "" || len(st.Rounds) != 1 || len(l) != 1 {
		t.Errorf("%+v, and the user is told %+v", st, l)
	}
	// Said to the builder afterwards, without a word about the result.
	say("now smaller", control.ModeSteer)
	hears(built, "now smaller")
	goOn <- struct{}{}
	hears(checked, "now smaller")
	goOn <- struct{}{}
}

// Whichever of the two is at its limit, checked work is taken up again when the
// limit ends, by the one the user chose, and checked. So it is when the user
// signed in again.
func TestCheckedWorkGoesOnWhenTheLimitEnds(t *testing.T) {
	limit, out := errors.New("You've hit your limit, try again in 2 hours"), fmt.Errorf("Claude %w. Sign in there", control.ErrSignedOut)
	for _, c := range []struct {
		role, want, signIn string
		why                error
	}{
		{"", "shop has to wait: Claude reached its limit. It goes on by itself ", "", limit},
		{RoleVerifier, "shop is built, but the check has to wait: Claude reached its limit. It goes on by itself ", "", limit},
		{"", "shop has to wait: Claude is signed out on this computer. Sign in there. It goes on by itself ", "claude", out},
		{RoleVerifier, "shop is built, but the check has to wait: Claude is signed out on this computer. Sign in there. It goes on by itself ", "claude", out},
	} {
		role, want := c.role, c.want
		var free atomic.Bool
		var others atomic.Int32
		mgr := control.NewManager("m", func(_ context.Context, s control.SpawnSpec, _ string) (control.WorkerHandle, error) {
			return funcWorker(func(string) (string, error) {
				if s.Role == role && s.Runner != "claude" {
					others.Add(1)
				}
				if s.Role == role && !free.Load() {
					return "", c.why
				}
				return "built\nVERDICT: PASS", nil
			}), nil
		})
		mgr.SetRunners(func() []string { return []string{"claude", "other"} })
		eng := NewEngine(mgr, nil, &slowDisk{})
		eng.pollDur = time.Millisecond
		mgr.SetChecked(eng.Start, eng.GoOn, eng.Working)
		b, err := eng.Start(context.Background(), control.SpawnSpec{Name: "shop", InitialPrompt: "g", Runner: "claude", Check: &control.Check{Runner: "claude"}})
		if err != nil {
			t.Fatal(err)
		}
		eventually(t, "an end", func() bool { return eng.Running() == 0 })
		if cards, _ := mgr.ListCards(context.Background(), true); len(cards) != 1 || !strings.HasPrefix(cards[0].Headline, want) || !strings.HasPrefix(cards[0].Question, "Shall Other ") {
			t.Errorf("the user is told %+v", cards)
		}
		eventually(t, "a wait", func() bool {
			st, _ := mgr.Get(context.Background(), b.ID)
			return !st.GoesOn.IsZero() && st.SignIn == c.signIn
		})
		free.Store(true)
		if err := mgr.GoOnAt(b.ID, time.Now().Add(50*time.Millisecond), ""); err != nil {
			t.Fatal(err)
		}
		eventually(t, "a good end", func() bool { return eng.List()[0].Status == StatusPassed })
		if n := others.Load(); n > 0 {
			t.Errorf("somebody the user did not choose was asked %d times", n)
		}
		_ = mgr.Stop(context.Background(), "all")
	}
}

// When the user only wants it checked, somebody other than its maker checks it,
// and if that one cannot, another does without the user hearing of it.
func TestWhoeverIsFreeChecks(t *testing.T) {
	var mu sync.Mutex
	var asked []string
	mgr := control.NewManager("m", func(_ context.Context, s control.SpawnSpec, _ string) (control.WorkerHandle, error) {
		return funcWorker(func(p string) (string, error) {
			mu.Lock()
			defer mu.Unlock()
			if s.Role != RoleVerifier {
				return "built", nil
			}
			asked = append(asked, s.Runner)
			if len(asked) == 1 {
				return "", errors.New("out of credit")
			}
			if !strings.Contains(p, "a blue shop") {
				t.Errorf("the second checker does not know what to check: %q", p)
			}
			return "VERDICT: PASS", nil
		}), nil
	})
	defer mgr.Stop(context.Background(), "all")
	mgr.SetRunners(func() []string { return []string{"maker", "b", "c"} })
	eng := NewEngine(mgr, nil, &slowDisk{})
	eng.pollDur = time.Millisecond
	if _, err := eng.Start(context.Background(), control.SpawnSpec{Name: "shop", InitialPrompt: "a blue shop", Runner: "maker", Check: &control.Check{}}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "a good end", func() bool { return eng.List()[0].Status == StatusPassed })
	mu.Lock()
	defer mu.Unlock()
	if len(asked) != 2 || asked[0] == asked[1] || slices.Contains(asked, "maker") {
		t.Errorf("checked by %q", asked)
	}
	if cards, _ := mgr.ListCards(context.Background(), true); len(cards) != 1 || cards[0].Kind == control.CardError {
		t.Errorf("the user is told %+v", cards)
	}
}

// "Darker", then "undo that" while it is built or checked: both are gone, and
// nobody goes on with it.
func TestUndoWhileCheckedWorkGoesOn(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	for _, during := range []string{"building", "verifying"} {
		t.Run(during, func(t *testing.T) {
			ctx, dir := context.Background(), t.TempDir()
			file, busy := filepath.Join(dir, "a.txt"), make(chan string, 9)
			var again atomic.Bool
			mgr := control.NewManager("m", func(_ context.Context, s control.SpawnSpec, _ string) (control.WorkerHandle, error) {
				check := s.Role == RoleVerifier
				return ctxWorker(func(ctx context.Context, p string) (string, error) {
					if !check {
						text := "blue"
						if again.Load() {
							text = "dark"
						}
						_ = os.WriteFile(file, []byte(text), 0o600)
					}
					if again.Load() && check == (during == "verifying") {
						busy <- "busy"
						<-ctx.Done()
						return "", ctx.Err()
					}
					return "built\nVERDICT: PASS", nil
				}), nil
			})
			defer mgr.Stop(ctx, "all")
			mgr.KeepCopies(&undo.Store{Dir: t.TempDir()}, nil)
			mgr.SetProofHook(func(_ context.Context, _ control.AgentState, turn control.Turn) *control.WorkCard {
				return &control.WorkCard{Headline: turn.Reply, DiffStat: turn.DiffStat}
			})
			eng := NewEngine(mgr, nil, &slowDisk{})
			eng.pollDur = time.Millisecond
			mgr.SetChecked(eng.Start, eng.GoOn, eng.Working)
			is := func(want string) {
				t.Helper()
				if b, _ := os.ReadFile(file); string(b) != want {
					t.Fatalf("the file says %q, want %q", b, want)
				}
			}
			b, err := eng.Start(ctx, control.SpawnSpec{InitialPrompt: "g", Cwd: dir, Runner: "claude", Check: &control.Check{Runner: "claude"}})
			if err != nil {
				t.Fatal(err)
			}
			eventually(t, "an end", func() bool { return eng.Running() == 0 })
			blue := eng.List()[0].FinalCardID
			again.Store(true)
			darker := func() {
				t.Helper()
				if _, err := mgr.ReplyCard(ctx, blue, control.CardReply{Text: "darker"}); err != nil {
					t.Fatal(err)
				}
				<-busy
				is("dark")
			}
			darker()
			if c, err := mgr.ReplyCard(ctx, blue, control.CardReply{Action: "undo"}); err != nil || !c.Undone {
				t.Fatalf("%+v, %v", c, err)
			}
			is("")
			if n := eng.Running(); n != 0 {
				t.Error("it is still worked on")
			}
			if _, err := mgr.ReplyCard(ctx, blue, control.CardReply{Action: "redo"}); err != nil {
				t.Fatal(err)
			}
			is("blue")

			// With another wish in it, it is more than that result.
			darker()
			if _, err := mgr.Send(ctx, b.ID, control.SendRequest{Prompt: "and add a shop"}); err != nil {
				t.Fatal(err)
			}
			var no *control.UndoError
			if _, err := mgr.ReplyCard(ctx, blue, control.CardReply{Action: "undo"}); !errors.As(err, &no) || !strings.Contains(no.Text, "being worked on") {
				t.Errorf("%v", err)
			}
			is("dark")
		})
	}
}
