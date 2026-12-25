package fleet

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/stream"
	"github.com/atakang7/axon/v2/internal/timers"
)

// onOff is a machine with one project that can be switched off, also in the
// middle of an answer.
type onOff struct {
	*control.Manager
	srv       *httptest.Server
	off, mute atomic.Bool
	empty     atomic.Bool
	slow      atomic.Bool
	refuses   atomic.Bool // no worker can start
	noDisk    atomic.Bool // the folder isn't there
}

func startsNow(t *testing.T, m *onOff) []control.AgentState {
	t.Helper()
	if no := m.StartDue(t.Context()); len(no) != 0 {
		t.Fatal(no)
	}
	return agents(t, m)
}

func newOnOff(t *testing.T, name, project string, peers func() []control.PeerNode) *onOff {
	t.Helper()
	m := &onOff{}
	m.Manager = control.NewManager(name, func(context.Context, control.SpawnSpec, string) (control.WorkerHandle, error) {
		if m.noDisk.Load() {
			return nil, fmt.Errorf("%w: /there/my-shop", control.ErrNoFolder)
		}
		if m.refuses.Load() {
			return nil, errors.New("codex is signed out")
		}
		return &busyWorker{}, nil
	})
	m.SetPeerDiscovery(func(context.Context) []control.PeerNode { return peers() })
	h := control.Handler(m.Manager)
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if m.off.Load() {
			panic(http.ErrAbortHandler)
		}
		if r.URL.Path == "/v1/projects" {
			if m.slow.Load() {
				time.Sleep(1600 * time.Millisecond)
			}
			list := []control.Project{}
			if project != "" && !m.empty.Load() {
				list = append(list, control.Project{Name: project, Path: "/there/" + project})
			}
			_ = json.NewEncoder(w).Encode(list)
			return
		}
		if m.mute.Load() && r.Method == http.MethodPost {
			h.ServeHTTP(httptest.NewRecorder(), r)
			m.off.Store(true)
			panic(http.ErrAbortHandler)
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(func() {
		_ = m.Stop(context.Background(), "all")
		m.srv.Close()
	})
	return m
}

type shopIsAway struct {
	*Coordinator
	pc, lab *onOff
	file    string
	gone    bool // the lab is no longer in the list of machines either
}

func newShopIsAway(t *testing.T) *shopIsAway {
	s := &shopIsAway{file: filepath.Join(t.TempDir(), "later.json")}
	s.lab = newOnOff(t, "lab", "my-shop", func() []control.PeerNode { return nil })
	s.pc = newOnOff(t, "pc", "blog", func() []control.PeerNode {
		all := []control.PeerNode{{Name: "pc", Local: true}, {Name: "lab", BaseURL: s.lab.srv.URL}}
		if s.gone {
			all = all[:1]
		}
		return all
	})
	if err := s.pc.KeepLater(s.file); err != nil {
		t.Fatal(err)
	}
	s.back(t) // it was here once
	local := &control.HTTPClient{BaseURL: s.pc.srv.URL}
	s.Coordinator = &Coordinator{Local: local, Resolve: func(m string) (control.ControlPlane, string) {
		switch {
		case m == "" || m == "pc":
			return local, "pc"
		case m == "lab" && !s.gone:
			return local.On("lab"), "lab"
		}
		return local, "local"
	}}
	return s
}

func (s *shopIsAway) back(t *testing.T) []control.NotTaken {
	t.Helper()
	return s.pc.Back(t.Context(), "lab", &control.HTTPClient{BaseURL: s.lab.srv.URL})
}

func (s *shopIsAway) say(t *testing.T, args string) (string, string) {
	t.Helper()
	return s.Execute(t.Context(), "fleet_agents", args)
}

func agents(t *testing.T, m *onOff) []control.AgentState {
	t.Helper()
	all, err := m.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return all
}

const fixIt = `{"action":"spawn","project":"my shop","prompt":"fix the cart"}`

func TestWorkForAComputerThatIsOffStartsWhenItIsBack(t *testing.T) {
	for _, gone := range []bool{false, true} {
		s := newShopIsAway(t)
		s.gone = gone
		s.lab.off.Store(true)
		out, line := s.say(t, fixIt)
		if !strings.Contains(out, "starts when lab is back") || !strings.Contains(line, "nothing runs yet") {
			t.Fatalf("gone=%v: %s / %s", gone, out, line)
		}
		if a := agents(t, s.pc); len(a) != 1 || a[0].Kind != control.KindLater || a[0].Status != control.StatusWaiting {
			t.Fatalf("what is under way: %+v", a)
		}
		if out, line = s.say(t, `{"action":"queue","agent_id":"my shop","prompt":"and make it blue"}`); strings.Contains(line, "FAILED") {
			t.Fatal(out, line)
		}
		if err := s.pc.KeepLater(s.file); err != nil { // Axon was started again
			t.Fatal(err)
		}
		if s.back(t); len(agents(t, s.pc)) != 1 {
			t.Fatal("it did not wait")
		}
		s.lab.off.Store(false)
		if no := s.back(t); len(no) != 0 {
			t.Fatal(no)
		}
		s.back(t)
		a := agents(t, s.lab)
		if len(a) != 1 || a[0].Cwd != "/there/my-shop" || !strings.Contains(a[0].LastUserInput, "fix the cart") || !strings.Contains(a[0].LastUserInput, "blue") {
			t.Fatalf("on the lab: %+v", a)
		}
		if a := agents(t, s.pc); len(a) != 0 {
			t.Fatalf("still waits: %+v", a)
		}
	}
}

func TestWorkWhoseAnswerWasLostStartsOnce(t *testing.T) {
	s := newShopIsAway(t)
	s.lab.mute.Store(true) // it starts, and goes dark before it says so
	if out, line := s.say(t, fixIt); !strings.Contains(line, "nothing runs yet") {
		t.Fatal(out, line)
	}
	s.lab.mute.Store(false)
	s.lab.off.Store(false)
	s.back(t)
	if n := len(agents(t, s.lab)); n != 1 {
		t.Fatalf("started %d times", n)
	}
	if n := len(agents(t, s.pc)); n != 0 {
		t.Fatal("still waits")
	}
}

func TestWaitingWorkCanBeStoppedAndRefused(t *testing.T) {
	s := newShopIsAway(t)
	s.lab.off.Store(true)
	s.say(t, fixIt)
	if out, line := s.say(t, `{"action":"stop","agent_id":"my shop"}`); strings.Contains(line, "FAILED") || len(agents(t, s.pc)) != 0 {
		t.Fatal(out, line)
	}
	s.say(t, fixIt)
	s.lab.off.Store(false)
	s.lab.refuses.Store(true)
	no := s.back(t)
	kept := agents(t, s.pc)
	if len(no) != 1 || !no[0].Waits || no[0].Machine != "lab" || no[0].Prompt != "fix the cart" || len(kept) != 1 || !strings.Contains(kept[0].CurrentStep, "as soon as it can") {
		t.Fatalf("told %+v, kept %+v", no, kept)
	}
	if n := len(agents(t, s.lab)); n != 0 {
		t.Fatal("it was started all the same")
	}
	if again := s.back(t); len(again) != 0 {
		t.Errorf("told again: %+v", again)
	}
	s.lab.refuses.Store(false)
	if no := s.back(t); len(no) != 0 || len(agents(t, s.lab)) != 1 || len(agents(t, s.pc)) != 0 {
		t.Errorf("it could start now, but did not: %+v", no)
	}
}

// The time has come, but its worker can't start just then. What the user wanted
// done in the night is not gone in the morning, and isn't tried without end.
func TestWorkAtItsTimeKeepsTrying(t *testing.T) {
	s := newShopIsAway(t)
	if err := s.lab.KeepLater(filepath.Join(t.TempDir(), "later.json")); err != nil {
		t.Fatal(err)
	}
	s.say(t, inASecond)
	s.lab.refuses.Store(true)
	time.Sleep(1100 * time.Millisecond)
	no := s.lab.StartDue(t.Context())
	kept := agents(t, s.lab)
	if len(no) != 1 || !no[0].Waits || len(kept) != 1 || !strings.Contains(kept[0].CurrentStep, "as soon as it can") {
		t.Fatalf("told %+v, kept %+v", no, kept)
	}
	startsNow(t, s.lab) // told once
	s.lab.refuses.Store(false)
	if a := startsNow(t, s.lab); len(a) != 1 || a[0].Kind != "" {
		t.Errorf("it could start now, but did not: %+v", a)
	}

	s.say(t, inASecond)
	s.lab.refuses.Store(true)
	time.Sleep(1100 * time.Millisecond)
	for range 3 {
		s.lab.StartDue(t.Context())
	}
	s.lab.refuses.Store(false)
	if a := startsNow(t, s.lab); !slices.ContainsFunc(a, func(a control.AgentState) bool { return a.Kind == control.KindLater }) {
		t.Errorf("tried at every look: %+v", a)
	}
}

// A computer that wakes before its disk is in does not lose what was asked for.
func TestWorkWaitsForItsProjectToBeThere(t *testing.T) {
	for _, what := range []string{fixIt, strings.Replace(fixIt, `"spawn"`, `"spawn","seconds":1`, 1)} {
		s := newShopIsAway(t)
		s.lab.off.Store(true)
		s.say(t, what)
		time.Sleep(1200 * time.Millisecond)
		s.lab.off.Store(false)
		s.lab.empty.Store(true)
		no := s.back(t)
		kept := agents(t, s.pc)
		if len(no) != 1 || !no[0].Waits || !strings.Contains(no[0].Err.Error(), "my shop") || len(kept) != 1 || len(agents(t, s.lab)) != 0 {
			t.Fatalf("%s: told %+v, kept %+v", what, no, kept)
		}
		if !strings.Contains(kept[0].CurrentStep, "finds the project") {
			t.Errorf("it says it waits for something else: %s", kept[0].CurrentStep)
		}
		if again := s.back(t); len(again) != 0 {
			t.Errorf("told again: %+v", again)
		}
		s.lab.empty.Store(false)
		if no := s.back(t); len(no) != 0 || len(agents(t, s.lab)) != 1 || len(agents(t, s.pc)) != 0 {
			t.Errorf("%s: the project is back, but the work did not start: %+v", what, no)
		}
	}
}

// The time has come, but the disk with the folder isn't in yet.
func TestWorkAtItsTimeWaitsForItsFolder(t *testing.T) {
	s := newShopIsAway(t)
	if err := s.lab.KeepLater(filepath.Join(t.TempDir(), "later.json")); err != nil {
		t.Fatal(err)
	}
	s.say(t, inASecond)
	s.lab.noDisk.Store(true)
	time.Sleep(1100 * time.Millisecond)
	no := s.lab.StartDue(t.Context())
	kept := agents(t, s.lab)
	if len(no) != 1 || !no[0].Waits || len(kept) != 1 || !strings.Contains(kept[0].CurrentStep, "finds the project") {
		t.Fatalf("told %+v, kept %+v", no, kept)
	}
	startsNow(t, s.lab) // told once
	s.lab.noDisk.Store(false)
	if a := startsNow(t, s.lab); len(a) != 1 || a[0].Kind != "" {
		t.Errorf("the disk is in, but the work did not start: %+v", a)
	}
}

// The disk comes in after nine: what is done every day at nine is done today
// too, once, and tomorrow at nine again.
func TestADayIsNotLostToALateDisk(t *testing.T) {
	s := newShopIsAway(t)
	if err := s.lab.KeepLater(filepath.Join(t.TempDir(), "later.json")); err != nil {
		t.Fatal(err)
	}
	s.say(t, strings.Replace(inASecond, `"seconds":1`, `"seconds":1,"every":"day"`, 1))
	at := agents(t, s.lab)[0].FiresAt
	s.lab.noDisk.Store(true)
	time.Sleep(1100 * time.Millisecond)
	if no := s.lab.StartDue(t.Context()); len(no) != 1 || !no[0].Waits {
		t.Fatalf("told %+v", no)
	}
	startsNow(t, s.lab) // told once
	s.lab.noDisk.Store(false)
	startsNow(t, s.lab)
	a := startsNow(t, s.lab)
	slices.SortFunc(a, func(a, b control.AgentState) int { return strings.Compare(a.Kind, b.Kind) })
	if len(a) != 2 || a[0].Kind != "" || !a[1].FiresAt.Equal(at.AddDate(0, 0, 1)) || strings.Contains(a[1].CurrentStep, "finds") {
		t.Errorf("%+v", a)
	}
}

// The other computer knows the project, but not yet its folder.
func TestHandedOverWorkWaitsForItsFolder(t *testing.T) {
	s := newShopIsAway(t)
	s.lab.off.Store(true)
	s.say(t, fixIt)
	s.lab.off.Store(false)
	s.lab.noDisk.Store(true)
	if no := s.back(t); len(no) != 1 || !no[0].Waits || len(agents(t, s.pc)) != 1 {
		t.Fatalf("told %+v", no)
	}
	s.lab.noDisk.Store(false)
	if no := s.back(t); len(no) != 0 || len(agents(t, s.lab)) != 1 || len(agents(t, s.pc)) != 0 {
		t.Errorf("the disk is in, but the work did not start: %+v", no)
	}
}

// A computer that just started takes long to look through its folders.
func TestWorkWaitsForItsFolderToBeFound(t *testing.T) {
	s := newShopIsAway(t)
	s.pc.slow.Store(true)
	out, line := s.say(t, `{"action":"spawn","project":"blog","prompt":"fix it"}`)
	if a := agents(t, s.pc); len(a) != 1 || a[0].Cwd != "/there/blog" {
		t.Fatal(line, out, a)
	}
}

// A busy computer is not off: its project is found, and the work starts now.
func TestWorkOnABusyComputerStartsAtOnce(t *testing.T) {
	s := newShopIsAway(t)
	s.lab.slow.Store(true)
	out, line := s.say(t, `{"action":"spawn","project":"my-shop","prompt":"fix it"}`)
	if a := agents(t, s.lab); len(a) != 1 || a[0].Cwd != "/there/my-shop" {
		t.Fatal(line, out, a)
	}
}

// What is here does not wait for the others to answer.
func TestWorkHereDoesNotWaitForABusyComputer(t *testing.T) {
	s := newShopIsAway(t)
	s.lab.slow.Store(true)
	began := time.Now()
	out, line := s.say(t, `{"action":"spawn","project":"blog","prompt":"fix it"}`)
	if a := agents(t, s.pc); len(a) != 1 || time.Since(began) > 1400*time.Millisecond {
		t.Fatal(line, out, a, time.Since(began))
	}
}

func TestAnUnknownProjectDoesNotWait(t *testing.T) {
	s := newShopIsAway(t)
	s.lab.off.Store(true)
	if out, line := s.say(t, `{"action":"spawn","project":"bakery","prompt":"go"}`); !strings.Contains(line, "FAILED") || !strings.Contains(out, "bakery") {
		t.Fatal(out, line)
	}
	if n := len(agents(t, s.pc)); n != 0 {
		t.Fatal("it waits for nothing")
	}
	if _, line := s.say(t, `{"action":"spawn","machine":"lab","project":"bakery","new_project":true,"prompt":"go"}`); !strings.Contains(line, "nothing runs yet") {
		t.Fatal("something new on a machine that is off:", line)
	}
}

// Adding to work whose worker is gone is new work, also where nobody is home.
func TestAddingToWorkOnAComputerThatIsOffWaits(t *testing.T) {
	s := newShopIsAway(t)
	s.lab.off.Store(true)
	if out, line := s.say(t, `{"action":"steer","agent_id":"bakery","prompt":"make it blue"}`); !strings.Contains(line, "steer FAILED") || len(agents(t, s.pc)) != 0 {
		t.Fatal("nobody knows a bakery:", out, line)
	}
	if out, line := s.say(t, `{"action":"steer","agent_id":"my shop","prompt":"make it blue"}`); !strings.Contains(line, "nobody was told yet") {
		t.Fatal(out, line)
	}
	s.lab.off.Store(false)
	s.back(t)
	if a := agents(t, s.lab); len(a) != 1 || a[0].Cwd != "/there/my-shop" || !strings.Contains(a[0].LastUserInput, "blue") {
		t.Fatalf("on the lab: %+v", a)
	}
}

// Words for a terminal the user closed since, or whose computer went off, are
// still the user's words: somebody does it in that folder.
func TestWordsForATerminalThatIsGone(t *testing.T) {
	s := newShopIsAway(t)
	here, there := t.TempDir(), t.TempDir()
	closed := map[int]bool{99: true}
	bridge := func(dir string) *SessionBridge {
		sb := NewSessionBridge(dir, nil)
		sb.Alive = func(pid int) bool { return !closed[pid] }
		return sb
	}
	write := func(dir, pid, cwd string) {
		b, _ := json.Marshal(map[string]any{"pid": json.Number(pid), "cwd": cwd})
		if err := os.WriteFile(filepath.Join(dir, pid+".json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	blog, shop := t.TempDir(), t.TempDir()
	write(here, "11", blog)
	write(there, "22", shop)
	s.Sessions = bridge(here)
	s.Elsewhere = func(ctx context.Context, machine, tool, args string) (string, string, bool) {
		if s.lab.off.Load() {
			return `{"error":"it is off"}`, "FAILED", true
		}
		out, line := (&Coordinator{Sessions: bridge(there)}).Execute(ctx, tool, args)
		return out, line, true
	}
	do := func(args string) (string, string) { return s.Execute(t.Context(), "code_sessions", args) }

	if out, _ := do(`{"action":"message","target":"tui-99","prompt":"hi"}`); !strings.Contains(out, "error") {
		t.Errorf("a terminal nobody ever saw took a message: %s", out)
	}
	do(`{"action":"list"}`)
	for _, target := range []string{"tui-11", "lab:tui-22"} {
		if out, line := do(`{"action":"message","target":"` + target + `","prompt":"make it blue"}`); !strings.Contains(out, "delivered") {
			t.Fatalf("%s is open: %s, %s", target, out, line)
		}
	}
	if n := len(agents(t, s.pc)) + len(agents(t, s.lab)); n != 0 {
		t.Fatalf("%d agents besides the open terminals", n)
	}

	closed[11] = true
	if out, line := do(`{"action":"message","target":"tui-11","prompt":"make it red"}`); strings.Contains(line, "FAILED") {
		t.Fatal(out, line)
	}
	if a := agents(t, s.pc); len(a) != 1 || a[0].Cwd != blog || a[0].LastUserInput != "make it red" {
		t.Errorf("after the terminal closed: %+v", a)
	}

	s.lab.off.Store(true)
	for _, args := range []string{
		`{"action":"message","target":"lab:tui-22","prompt":"make it green"}`,
		`{"action":"message","target":"lab:repo:my-shop","prompt":"add a cart"}`,
	} {
		if out, line := do(args); strings.Contains(line, "FAILED") || !strings.Contains(line, "when lab is back") {
			t.Errorf("%s: %s, %s", args, out, line)
		}
	}
	s.lab.off.Store(false)
	s.back(t)
	got := map[string]string{}
	for _, a := range agents(t, s.lab) {
		got[a.LastUserInput] = a.Cwd
	}
	if len(got) != 2 || got["make it green"] != shop || got["add a cart"] != "/there/my-shop" {
		t.Errorf("when it was back: %v", got)
	}
}

// "Stop" holds for a computer that sleeps too, for what ran when it was said.
func TestStopHoldsForAComputerThatIsOff(t *testing.T) {
	for _, gone := range []bool{false, true} {
		for name, c := range map[string]struct {
			say  string
			left int
		}{
			"the project":     {`{"action":"stop","agent_id":"my shop"}`, 1},
			"the machine":     {`{"action":"stop","agent_id":"all","machine":"lab"}`, 0},
			"an agent there":  {`{"action":"stop","agent_id":"lab:1","machine":"lab"}`, 1},
			"only this turn":  {`{"action":"interrupt","agent_id":"my shop"}`, 2},
			"nothing by that": {`{"action":"stop","agent_id":"the moon"}`, 2},
		} {
			t.Run(fmt.Sprint(name, gone), func(t *testing.T) {
				s := newShopIsAway(t)
				s.gone = gone
				for _, dir := range []string{"/there/my-shop", "/there/other"} {
					st, err := s.lab.Spawn(t.Context(), control.SpawnSpec{Cwd: dir, InitialPrompt: "go"})
					if err != nil {
						t.Fatal(err)
					}
					if dir == "/there/my-shop" {
						c.say = strings.Replace(c.say, "lab:1", st.ID, 1)
					}
				}
				s.lab.off.Store(true)
				out, line := s.say(t, c.say)
				if lost := strings.Contains(line, "FAILED"); lost != (name == "nothing by that") {
					t.Fatal(out, line)
				}
				if !strings.Contains(line, "FAILED") && !strings.Contains(out, "nothing_ended_yet") {
					t.Fatal("it says it is done:", out)
				}
				s.say(t, c.say) // said twice is one wish
				if a := agents(t, s.pc); len(a) != 0 && !(len(a) == 1 && a[0].Ends) {
					t.Fatalf("one wish: %+v", a)
				}
				s.lab.off.Store(false)
				newer, err := s.lab.Spawn(t.Context(), control.SpawnSpec{Cwd: "/there/newer", InitialPrompt: "go"})
				if err != nil {
					t.Fatal(err)
				}
				if no := s.back(t); len(no) != 0 {
					t.Fatal(no)
				}
				left := agents(t, s.lab)
				if len(left) != c.left+1 {
					t.Fatalf("left: %+v", left)
				}
				for _, a := range left {
					if a.ID == newer.ID && a.Halted {
						t.Error("work from after it was said was ended")
					}
					if name == "only this turn" && a.Cwd == "/there/my-shop" && !a.Halted {
						t.Errorf("it went on: %+v", a)
					}
				}
			})
		}
	}
}

// "Stop the shop. No, let it go on", while its computer is off: it goes on.
func TestAStopThatWaitsCanBeTakenBack(t *testing.T) {
	for _, stop := range []string{
		`{"action":"stop","agent_id":"my shop"}`,
		`{"action":"interrupt","agent_id":"my shop"}`,
		`{"action":"stop","agent_id":"all","machine":"lab"}`,
	} {
		t.Run(stop, func(t *testing.T) {
			s := newShopIsAway(t)
			st, err := s.lab.Spawn(t.Context(), control.SpawnSpec{Cwd: "/there/my-shop", InitialPrompt: "go"})
			if err != nil {
				t.Fatal(err)
			}
			s.lab.off.Store(true)
			s.say(t, stop)
			list, _ := s.say(t, `{"action":"list"}`)
			a := agents(t, s.pc)
			if len(a) != 1 || a[0].Name == "" || !strings.Contains(list, a[0].ID) || !strings.Contains(list, "when lab is back") {
				t.Fatalf("the user can't see it: %s", list)
			}
			if out, line := s.say(t, `{"action":"stop","agent_id":"`+a[0].ID+`"}`); strings.Contains(line, "FAILED") {
				t.Fatal(out, line)
			}
			s.lab.off.Store(false)
			if no := s.back(t); len(no) != 0 {
				t.Fatal(no)
			}
			if a := agents(t, s.lab); len(a) != 1 || a[0].ID != st.ID || a[0].Halted {
				t.Errorf("it was ended all the same: %+v", a)
			}
		})
	}
}

// "Stop everything" reaches the computers that are off when they are back, and
// what was asked for after it still starts.
func TestStopEverythingAndThenGoOn(t *testing.T) {
	s := newShopIsAway(t)
	if _, err := s.lab.Spawn(t.Context(), control.SpawnSpec{Name: "old", Cwd: "/there/my-shop", InitialPrompt: "go"}); err != nil {
		t.Fatal(err)
	}
	s.lab.off.Store(true)
	if out, _ := s.say(t, `{"action":"stop","agent_id":"all"}`); !strings.Contains(out, `"off_now_stopped_when_back":["lab"]`) {
		t.Fatal(out)
	}
	if out, line := s.say(t, fixIt); strings.Contains(line, "FAILED") {
		t.Fatal(out)
	}
	s.lab.off.Store(false)
	s.back(t)
	if a := agents(t, s.lab); len(a) != 1 || a[0].Name == "old" {
		t.Fatalf("%+v", a)
	}
}

const inASecond = `{"action":"spawn","project":"my shop","prompt":"fix the cart","seconds":1}`

// "Do it tonight" waits on the computer that will do it, whether that is on,
// asleep when it is said, or started again in between.
func TestWorkForLaterStartsAtItsTime(t *testing.T) {
	for _, off := range []bool{false, true} {
		s := newShopIsAway(t)
		file := filepath.Join(t.TempDir(), "later.json")
		if err := s.lab.KeepLater(file); err != nil {
			t.Fatal(err)
		}
		s.lab.off.Store(off)
		at := time.Now().Add(time.Second)
		out, line := s.say(t, inASecond)
		// Finding out that the lab is off can take longer than that second. Its
		// time has come by then, and only the lab is missing.
		missing := off && !time.Now().Before(at) && strings.Contains(out, "starts when lab is back")
		if !missing && !strings.Contains(out, "starts at ") || !strings.Contains(line, "nothing runs yet") {
			t.Fatal(out, line)
		}
		if off {
			s.lab.off.Store(false)
			if no := s.back(t); len(no) != 0 {
				t.Fatal(no)
			}
		}
		if a := agents(t, s.pc); len(a) != 0 {
			t.Fatalf("it is the lab's: %+v", a)
		}
		if a := startsNow(t, s.lab); time.Now().Before(at) && (len(a) != 1 || a[0].Kind != control.KindLater) {
			t.Fatalf("too early: %+v", a)
		}
		if err := s.lab.KeepLater(file); err != nil { // Axon was started again
			t.Fatal(err)
		}
		time.Sleep(time.Until(at.Add(1100 * time.Millisecond)))
		startsNow(t, s.lab)
		a := startsNow(t, s.lab)
		if len(a) != 1 || a[0].Kind != "" || a[0].Cwd != "/there/my-shop" || a[0].LastUserInput != "fix the cart" {
			t.Fatalf("at its time: %+v", a)
		}
	}
}

// A damaged file must not end "do it tonight" for good.
func TestWorkCanWaitAgainAfterItsFileWasDamaged(t *testing.T) {
	s := newShopIsAway(t)
	file := filepath.Join(t.TempDir(), "later.json")
	if err := os.WriteFile(file, []byte(`{"work":[{"id":"later`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.lab.KeepLater(file); err != nil {
		t.Fatal(err)
	}
	if out, line := s.say(t, inASecond); !strings.Contains(line, "nothing runs yet") {
		t.Fatal(out, line)
	}
	if b, _ := os.ReadFile(file + ".damaged"); len(b) == 0 {
		t.Error("the damaged file is gone")
	}
}

func TestWorkForLaterCanBeStoppedAndAddedTo(t *testing.T) {
	s := newShopIsAway(t)
	if err := s.lab.KeepLater(filepath.Join(t.TempDir(), "later.json")); err != nil {
		t.Fatal(err)
	}
	s.say(t, strings.Replace(inASecond, `{`, `{"name":"tonight",`, 1))
	if out, line := s.say(t, `{"action":"queue","agent_id":"tonight","prompt":"and blue"}`); strings.Contains(line, "FAILED") {
		t.Fatal(out)
	}
	if a := agents(t, s.lab); len(a) != 1 || !strings.Contains(a[0].LastUserInput, "blue") {
		t.Fatalf("%+v", a)
	}
	if out, line := s.say(t, `{"action":"stop","agent_id":"my shop"}`); strings.Contains(line, "FAILED") {
		t.Fatal(out)
	}
	time.Sleep(1100 * time.Millisecond)
	if a := startsNow(t, s.lab); len(a) != 0 {
		t.Fatalf("it started: %+v", a)
	}
}

// What waits for a computer that is off is ended by a stop said after it.
func TestStopEndsWhatStillWaits(t *testing.T) {
	s := newShopIsAway(t)
	s.lab.off.Store(true)
	s.say(t, fixIt)
	if out, line := s.say(t, `{"action":"stop","agent_id":"all","machine":"lab"}`); strings.Contains(line, "FAILED") {
		t.Fatal(out)
	}
	s.lab.off.Store(false)
	s.back(t)
	if a := agents(t, s.lab); len(a) != 0 {
		t.Fatalf("%+v", a)
	}
}

// An Axon that knows no set times must not start tonight's work now.
func TestAnOlderAxonDoesNotStartTooEarly(t *testing.T) {
	s := newShopIsAway(t)
	h := control.Handler(s.lab.Manager)
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			b, _ := io.ReadAll(r.Body)
			b = []byte(strings.Replace(string(b), `"kind":"later",`, "", 1))
			r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(b)), int64(len(b))
		}
		h.ServeHTTP(w, r)
	}))
	defer old.Close()
	there := &control.HTTPClient{BaseURL: old.URL}
	s.Coordinator = &Coordinator{Local: there, Resolve: func(string) (control.ControlPlane, string) { return there, "lab" }}
	out, line := s.say(t, `{"action":"spawn","cwd":"/there/my-shop","prompt":"fix the cart","seconds":60}`)
	if !strings.Contains(line, "FAILED") || !strings.Contains(out, "older") {
		t.Fatal(out, line)
	}
	if a := agents(t, s.lab); len(a) != 0 {
		t.Fatalf("it runs: %+v", a)
	}
}

// What is wanted now does not become a part of what is wanted tonight.
func TestNowIsNotTonight(t *testing.T) {
	s := newShopIsAway(t)
	if err := s.lab.KeepLater(filepath.Join(t.TempDir(), "later.json")); err != nil {
		t.Fatal(err)
	}
	daily := strings.Replace(inASecond, `"seconds":1`, `"seconds":1,"every":"day"`, 1)
	if out, _ := s.say(t, daily); !strings.Contains(out, "then every day") {
		t.Fatal(out)
	}
	if out, line := s.say(t, `{"action":"steer","agent_id":"my shop","prompt":"make it green"}`); strings.Contains(line, "FAILED") {
		t.Fatal(out)
	}
	if a := agents(t, s.lab); len(a) != 2 || strings.Contains(a[0].LastUserInput, "cart") == strings.Contains(a[1].LastUserInput, "cart") {
		t.Fatalf("%+v", a)
	}
	s.say(t, `{"action":"stop","agent_id":"my shop"}`)
	time.Sleep(1100 * time.Millisecond)
	startsNow(t, s.lab)
	a := startsNow(t, s.lab) // once a day, not twice
	if len(a) != 2 {
		t.Fatalf("at its time: %+v", a)
	}
	s.say(t, `{"action":"stop","agent_id":"my shop"}`) // who works, then what comes back
	s.say(t, `{"action":"stop","agent_id":"my shop"}`)
	if a = agents(t, s.lab); len(a) != 0 {
		t.Fatalf("%+v", a)
	}
}

// A computer that was off at its hour does it once when it is back, and then at
// its hour again, not at the hour somebody switched it on.
func TestWhatWasMissedKeepsItsHour(t *testing.T) {
	s := newShopIsAway(t)
	if err := s.lab.KeepLater(filepath.Join(t.TempDir(), "later.json")); err != nil {
		t.Fatal(err)
	}
	s.lab.off.Store(true)
	daily := strings.Replace(fixIt, `"spawn"`, `"spawn","seconds":1,"every":"day"`, 1)
	if out, line := s.say(t, daily); strings.Contains(line, "FAILED") {
		t.Fatal(out)
	}
	at := agents(t, s.pc)[0].FiresAt
	time.Sleep(3500 * time.Millisecond) // it is off for a while longer
	s.lab.off.Store(false)
	if no := s.back(t); len(no) != 0 {
		t.Fatalf("%+v", no)
	}
	runs, comes := 0, 0
	for _, a := range agents(t, s.lab) {
		if a.Kind != control.KindLater {
			runs++
			continue
		}
		comes++
		if off := a.FiresAt.Sub(at.AddDate(0, 0, 1)); off < -time.Second || off > 1500*time.Millisecond {
			t.Errorf("due at %s, comes back at %s", at, a.FiresAt)
		}
	}
	if runs != 1 || comes != 1 || len(agents(t, s.pc)) != 0 {
		t.Errorf("runs %d, comes back %d, still here %+v", runs, comes, agents(t, s.pc))
	}
}

// One time that can't start does not end what comes back every day.
func TestOneRefusalDoesNotEndWhatComesBack(t *testing.T) {
	s := newShopIsAway(t)
	if err := s.lab.KeepLater(filepath.Join(t.TempDir(), "later.json")); err != nil {
		t.Fatal(err)
	}
	s.lab.off.Store(true)
	s.say(t, strings.Replace(fixIt, `"spawn"`, `"spawn","seconds":1,"every":"day"`, 1))
	time.Sleep(1200 * time.Millisecond)
	s.lab.off.Store(false)
	s.lab.refuses.Store(true)
	no := s.back(t)
	if len(no) != 1 || !strings.Contains(no[0].Err.Error(), "signed out") {
		t.Fatalf("the user does not hear why: %+v", no)
	}
	there := agents(t, s.lab)
	if len(there) != 1 || there[0].Kind != control.KindLater || there[0].Every == "" {
		t.Fatalf("it never comes back: %+v", there)
	}
	if d := no[0].Next.Sub(there[0].FiresAt).Abs(); d > 2*time.Second {
		t.Errorf("the user hears %s, it comes back at %s", no[0].Next, there[0].FiresAt)
	}
	if again := s.back(t); len(again) != 0 || len(agents(t, s.lab)) != 1 || len(agents(t, s.pc)) != 0 {
		t.Errorf("handed over twice: %+v", again)
	}
}

// A project that can't be found today, on a disk that isn't in, does not end
// what comes back every day. The user hears it once, not at every look.
func TestAMissingProjectDoesNotEndWhatComesBack(t *testing.T) {
	s := newShopIsAway(t)
	if err := s.lab.KeepLater(filepath.Join(t.TempDir(), "later.json")); err != nil {
		t.Fatal(err)
	}
	s.lab.off.Store(true)
	s.say(t, strings.Replace(fixIt, `"spawn"`, `"spawn","seconds":1,"every":"day"`, 1))
	time.Sleep(1200 * time.Millisecond)
	s.lab.off.Store(false)
	s.lab.empty.Store(true)
	no := s.back(t)
	kept := agents(t, s.pc)
	if len(no) != 1 || !no[0].Waits || len(kept) != 1 {
		t.Fatalf("told %+v, kept %+v", no, kept)
	}
	if again := s.back(t); len(again) != 0 {
		t.Errorf("told again: %+v", again)
	}
	s.lab.empty.Store(false)
	if no := s.back(t); len(no) != 0 {
		t.Errorf("%+v", no)
	}
	there := agents(t, s.lab) // today's, and the one that comes back
	slices.SortFunc(there, func(a, b control.AgentState) int { return strings.Compare(a.Kind, b.Kind) })
	if len(there) != 2 || there[0].Kind != "" || there[1].Every == "" || time.Until(there[1].FiresAt) < 23*time.Hour || len(agents(t, s.pc)) != 0 {
		t.Errorf("the project is back, but not the work: %+v", there)
	}
}

// "Make it nine", "do it now after all": what waits for its time moves.
func TestWhatWaitsCanBeMoved(t *testing.T) {
	s := newShopIsAway(t)
	if err := s.lab.KeepLater(filepath.Join(t.TempDir(), "later.json")); err != nil {
		t.Fatal(err)
	}
	s.pc.SetTimers(timers.New(stream.New()))
	tonight := strings.Replace(inASecond, `"seconds":1`, `"seconds":3600,"every":"day"`, 1)
	s.say(t, tonight)
	s.say(t, `{"action":"remind","name":"pasta","seconds":600}`)
	if out, line := s.say(t, `{"action":"move","seconds":60}`); !strings.Contains(line, "which one") {
		t.Fatal(out)
	}
	if out, line := s.say(t, `{"action":"move","agent_id":"the pasta timer","seconds":1200}`); !strings.Contains(line, "moved: pasta rings in 20m") {
		t.Fatal(line, out)
	}
	if _, line := s.say(t, `{"action":"move","agent_id":"pasta"}`); !strings.Contains(line, "FAILED") {
		t.Fatal(line)
	}
	if out, line := s.say(t, `{"action":"move","agent_id":"my shop","seconds":7200}`); !strings.Contains(line, "then every day") {
		t.Fatal(line, out)
	}
	nine := time.Now().Add(26 * time.Hour).Truncate(time.Minute)
	if out, line := s.say(t, `{"action":"move","agent_id":"pasta","at":"`+nine.Format("2006-01-02 15:04")+`"}`); !strings.Contains(line, "rings at "+nine.Format("Mon 2 Jan 15:04")) {
		t.Fatal(line, out)
	}
	due := func() time.Time {
		for _, a := range agents(t, s.lab) {
			if a.Kind == control.KindLater && a.Every != "" {
				return a.FiresAt
			}
		}
		t.Fatal("it no longer comes back")
		return time.Time{}
	}
	at := due()
	if in := time.Until(at); in < 119*time.Minute || in > 2*time.Hour {
		t.Fatal(in)
	}
	if out, line := s.say(t, `{"action":"move","agent_id":"my shop"}`); !strings.Contains(line, "starts now") {
		t.Fatal(line, out)
	}
	if a := startsNow(t, s.lab); len(a) != 2 || !due().Equal(at) {
		t.Fatalf("%+v", a)
	}
	if out, line := s.say(t, `{"action":"move","agent_id":"nothing","seconds":60}`); !strings.Contains(line, "FAILED") {
		t.Fatal(line, out)
	}
}

// How work is done can be said until it starts, on a computer that is off too.
func TestWhatWaitsCanBeDoneAnotherWay(t *testing.T) {
	s := newShopIsAway(t)
	if err := s.lab.KeepLater(filepath.Join(t.TempDir(), "later.json")); err != nil {
		t.Fatal(err)
	}
	s.say(t, inASecond)
	if out, line := s.say(t, `{"action":"configure","agent_id":"my shop","model":"big-one","no_reasoning":true}`); !strings.HasPrefix(line, "configured") {
		t.Fatal(line, out)
	}
	time.Sleep(1100 * time.Millisecond)
	a := startsNow(t, s.lab)
	if len(a) != 1 || a[0].Kind == control.KindLater || a[0].Model != "big-one" || !a[0].NoReasoning {
		t.Fatalf("%+v", a)
	}

	s = newShopIsAway(t)
	s.lab.off.Store(true)
	s.say(t, `{"action":"spawn","project":"my shop","prompt":"make the button green"}`)
	if out, line := s.say(t, `{"action":"configure","agent_id":"my shop","model":"big-one"}`); !strings.HasPrefix(line, "configured") {
		t.Fatal(line, out)
	}
	s.lab.off.Store(false)
	s.back(t)
	if a := agents(t, s.lab); len(a) != 1 || a[0].Model != "big-one" {
		t.Fatalf("%+v", a)
	}
}

// Words to somebody at work on a computer that is off reach them when it is
// back, not somebody new.
func TestWordsWaitForAWorkerOnAComputerThatIsOff(t *testing.T) {
	for _, to := range []string{`"machine":"lab","agent_id":"cart fixer"`, `"agent_id":"lab:w1"`, `"machine":"lab"`, `"agent_id":"my shop"`} {
		t.Run(to, func(t *testing.T) {
			s := newShopIsAway(t)
			s.lab.off.Store(false)
			if _, err := s.lab.Spawn(t.Context(), control.SpawnSpec{Name: "cart fixer", Project: "my-shop", Cwd: "/there/my-shop", InitialPrompt: "a cart"}); err != nil {
				t.Fatal(err)
			}
			s.back(t)
			s.lab.off.Store(true)
			for _, words := range []string{"make it green", "and round"} {
				if out, line := s.say(t, `{"action":"steer",`+to+`,"prompt":"`+words+`"}`); strings.Contains(line, "FAILED") {
					t.Fatal(line, out)
				}
			}
			if all := agents(t, s.pc); len(all) == 0 || !all[0].Tell || all[0].CurrentStep != "is told when lab is back" {
				t.Fatalf("what waits: %+v", all)
			}
			s.lab.off.Store(false)
			if no := s.back(t); len(no) != 0 {
				t.Fatal(no)
			}
			all := agents(t, s.lab)
			if len(all) != 1 || !strings.Contains(all[0].LastUserInput, "and round") {
				t.Fatalf("on the lab: %+v", all)
			}
			if left := agents(t, s.pc); len(left) != 0 {
				t.Fatalf("still waits: %+v", left)
			}
		})
	}
}

func TestWordsForAWorkerWhoIsGone(t *testing.T) {
	s := newShopIsAway(t)
	s.lab.off.Store(false)
	s.back(t)
	s.lab.off.Store(true)
	// A worker nobody can see is not said to be nowhere.
	if _, line := s.say(t, `{"action":"steer","agent_id":"cart fixer","prompt":"make it green"}`); !strings.Contains(line, "lab is off") {
		t.Fatal(line)
	}
	s.say(t, `{"action":"steer","agent_id":"my shop","prompt":"make it green"}`)
	s.say(t, `{"action":"steer","machine":"lab","agent_id":"cart fixer","prompt":"make it blue"}`)
	s.lab.off.Store(false)
	no := s.back(t)
	if all := agents(t, s.lab); len(all) != 1 || all[0].Cwd != "/there/my-shop" || all[0].LastUserInput != "make it green" {
		t.Fatalf("the project's words are new work: %+v", all)
	}
	if len(no) != 1 || no[0].Prompt != "make it blue" {
		t.Fatalf("words nobody can take are told: %+v", no)
	}
}

// Whoever is stopped is not told anything first, and stopping them is not only
// taking the words back.
func TestStoppingAWorkerWithWordsWaiting(t *testing.T) {
	s := newShopIsAway(t)
	s.lab.off.Store(false)
	if _, err := s.lab.Spawn(t.Context(), control.SpawnSpec{Name: "cart fixer", Project: "my-shop", Cwd: "/there/my-shop", InitialPrompt: "a cart"}); err != nil {
		t.Fatal(err)
	}
	s.back(t)
	s.lab.off.Store(true)
	s.say(t, `{"action":"steer","machine":"lab","agent_id":"cart fixer","prompt":"make it green"}`)
	if out, line := s.say(t, `{"action":"stop","machine":"lab","agent_id":"cart fixer"}`); !strings.HasPrefix(line, "kept:") {
		t.Fatal(line, out)
	}
	s.lab.off.Store(false)
	if no := s.back(t); len(no) != 0 || len(agents(t, s.lab)) != 0 {
		t.Fatal(no, agents(t, s.lab))
	}
}

// A computer that goes off while it is told something may have heard it: it
// hears it once.
func TestWordsWhoseAnswerIsLostAreHeardOnce(t *testing.T) {
	s := newShopIsAway(t)
	s.lab.off.Store(false)
	if _, err := s.lab.Spawn(t.Context(), control.SpawnSpec{Name: "cart fixer", Project: "my-shop", Cwd: "/there/my-shop", InitialPrompt: "a cart"}); err != nil {
		t.Fatal(err)
	}
	s.back(t)
	s.lab.mute.Store(true)
	out, line := s.say(t, `{"action":"steer","agent_id":"cart fixer","prompt":"make it green"}`)
	if !strings.Contains(line, "nobody was told yet") {
		t.Fatal(line, out)
	}
	turn := agents(t, s.lab)[0].Turn
	s.lab.mute.Store(false)
	s.lab.off.Store(false)
	if no := s.back(t); len(no) != 0 {
		t.Fatal(no)
	}
	if all := agents(t, s.lab); len(all) != 1 || all[0].LastUserInput != "make it green" || all[0].Turn != turn || all[0].QueueDepth != 0 {
		t.Fatalf("on the lab: %+v", all)
	}
	if left := agents(t, s.pc); len(left) != 0 {
		t.Fatalf("still waits: %+v", left)
	}
}

// Words for a worker who is gone when their computer is back are about what
// they made: somebody goes on with that, and knows what was made.
func TestWordsForAWorkerWhoIsGoneByThen(t *testing.T) {
	for name, to := range map[string]string{"by id": "ID", "by machine": ""} {
		t.Run(name, func(t *testing.T) {
			s := newShopIsAway(t)
			ctx := t.Context()
			a, err := s.lab.Spawn(ctx, control.SpawnSpec{Name: "painter", Cwd: "/there/my-shop"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.lab.PublishCard(ctx, control.WorkCard{AgentID: a.ID, Cwd: a.Cwd, Project: "my-shop", Kind: control.CardDone, Headline: "The button is red"}); err != nil {
				t.Fatal(err)
			}
			if to != "" {
				to = a.ID
			}
			s.lab.off.Store(true)
			if out, line := s.say(t, `{"action":"steer","machine":"lab","agent_id":"`+to+`","prompt":"make it blue"}`); !strings.Contains(line, "nobody was told yet") {
				t.Fatal(out, line)
			}
			if err := s.lab.Stop(ctx, a.ID); err != nil {
				t.Fatal(err)
			}
			s.lab.off.Store(false)
			if not := s.back(t); len(not) != 0 {
				t.Fatalf("not taken: %+v", not)
			}
			got := agents(t, s.lab)
			if len(got) != 1 || got[0].Cwd != "/there/my-shop" || !strings.Contains(got[0].LastUserInput, "blue") || !strings.Contains(got[0].LastUserInput, "The button is red") {
				t.Fatalf("on the lab: %+v", got)
			}
		})
	}
}

// With results from two places nobody can tell which was meant. The user hears
// so, and nothing is changed in the wrong one.
func TestWordsForSomebodyGoneAreNotGuessed(t *testing.T) {
	s := newShopIsAway(t)
	for _, dir := range []string{"/there/my-shop", "/there/other"} {
		if _, err := s.lab.PublishCard(t.Context(), control.WorkCard{AgentID: "gone", Cwd: dir, Kind: control.CardDone, Headline: "Ready"}); err != nil {
			t.Fatal(err)
		}
	}
	s.lab.off.Store(true)
	s.say(t, `{"action":"steer","machine":"lab","prompt":"make it blue"}`)
	s.lab.off.Store(false)
	if not := s.back(t); len(not) != 1 || not[0].Prompt != "make it blue" || len(agents(t, s.lab)) != 0 {
		t.Fatalf("%+v, %+v", not, agents(t, s.lab))
	}
}
