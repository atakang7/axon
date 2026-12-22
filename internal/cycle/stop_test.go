package cycle

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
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
		if time.Since(start) > 5*time.Second {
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

// After a restart nobody waits for the verdict, so the checker goes home.
func TestARestartLeavesNoCheckerBehind(t *testing.T) {
	busy := make(chan string, 4)
	mgr := control.NewManager("m", func(_ context.Context, s control.SpawnSpec, _ string) (control.WorkerHandle, error) {
		return patientWorker{busy: busy, role: s.Role}, nil
	})
	defer mgr.Stop(context.Background(), "all")
	b, _ := mgr.Spawn(context.Background(), control.SpawnSpec{Name: "b"})
	v, _ := mgr.Spawn(context.Background(), control.SpawnSpec{Name: "b check", Role: RoleVerifier, For: b.ID})
	disk := &slowDisk{last: []byte(`[{"id":"cycle-1","status":"running","builder_agent_id":"` + b.ID + `","verifier_agent_id":"` + v.ID + `"}]`)}
	eng := NewEngine(mgr, nil, disk)
	eventually(t, "only the builder left", func() bool {
		l, _ := mgr.List(context.Background())
		return len(l) == 1 && l[0].ID == b.ID
	})
	if st := eng.List()[0]; st.Status != StatusStopped || !strings.Contains(st.Phase, "restart") {
		t.Fatalf("%+v", st)
	}
	NewEngine(mgr, nil, disk) // a second restart has nothing new to say
	if cards, _ := mgr.ListCards(context.Background(), true); len(cards) != 1 || !strings.Contains(cards[0].Headline, "restarted") || cards[0].CycleID == "" {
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
		if len(cards) != 1 || cards[0].Kind != control.CardError || cards[0].Headline != want {
			t.Errorf("the user is told %+v", cards)
		}
		_ = mgr.Stop(context.Background(), "all")
	}
}
