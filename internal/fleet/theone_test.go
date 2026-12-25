package fleet

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/feedback"
)

// Several who worked on one thing are no question when only one can be meant.
func TestTheOneTheUserCanOnlyMean(t *testing.T) {
	now := time.Now()
	a := func(id, cwd string, st control.AgentStatus, ago time.Duration) control.AgentState {
		return control.AgentState{ID: id, Cwd: cwd, Status: st, UpdatedAt: now.Add(-ago)}
	}
	old, late := a("pc:w1", "/shop", control.StatusIdle, time.Hour), a("pc:w2", "/shop", control.StatusIdle, time.Minute)
	busy, busy2 := a("pc:w3", "/shop", control.StatusWorking, 2*time.Hour), a("pc:w4", "/shop", control.StatusWorking, 0)
	for name, x := range map[string]struct {
		of   []control.AgentState
		want string
	}{
		"nobody":             {nil, ""},
		"the last one":       {[]control.AgentState{old, late}, "pc:w2"},
		"whatever the order": {[]control.AgentState{late, old}, "pc:w2"},
		"the one at work":    {[]control.AgentState{late, busy, old}, "pc:w3"},
		"two at work: ask":   {[]control.AgentState{late, busy, busy2}, "pc:w3 pc:w4"},
		"two computers: ask": {[]control.AgentState{late, a("lab:w1", "/shop", control.StatusIdle, 0)}, "pc:w2 lab:w1"},
		"two folders: ask":   {[]control.AgentState{late, a("pc:w9", "/old/shop", control.StatusWorking, 0)}, "pc:w2 pc:w9"},
	} {
		var got []string
		for _, h := range control.Meant(x.of, "shop", false) {
			got = append(got, h.ID)
		}
		if strings.Join(got, " ") != x.want {
			t.Errorf("%s: %v, not %q", name, got, x.want)
		}
	}
}

// A computer goes by the name it is called, not only the one it writes.
func TestAComputerByItsSpokenName(t *testing.T) {
	s := newShopIsAway(t)
	if out, line := s.say(t, `{"action":"spawn","machine":"The Lab","project":"my shop","prompt":"go"}`); !strings.Contains(line, "FAILED") {
		t.Error("an unknown computer was guessed:", out, line)
	}
	if out, line := s.say(t, `{"action":"spawn","machine":"L.A.B.","project":"my shop","prompt":"go"}`); strings.Contains(line, "FAILED") || len(agents(t, s.lab)) != 1 {
		t.Error("not found by its spoken name:", out, line)
	}
	if got := s.called(context.Background(), " Local "); got != "Local" {
		t.Errorf("this computer became %q", got)
	}
}

// "Make it green too", after whoever made it is gone, goes on from what they
// made: the new worker knows the result the user is talking about, whether they
// name the work or whoever did it.
func TestAddingToAResultGoesOnFromIt(t *testing.T) {
	for i, said := range []string{"my shop", "my shop", "Cart Fixer", "Cart Fixer"} {
		off, on, byName := i%2 == 1, "", i > 1
		if byName {
			on = "lab" // a name alone doesn't say which computer is off
		}
		s := newShopIsAway(t)
		r := feedback.New(feedback.Mesh{Manager: s.pc.Manager})
		s.Feedback = r
		made, err := s.lab.Spawn(t.Context(), control.SpawnSpec{Name: "cart fixer", Project: "my-shop", Cwd: t.TempDir(), InitialPrompt: "a cart button"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.lab.PublishCard(t.Context(), control.WorkCard{AgentID: made.ID, Project: made.Project, Cwd: made.Cwd, Kind: control.CardDone, Headline: "The cart has a button"}); err != nil {
			t.Fatal(err)
		}
		if err := s.lab.Stop(t.Context(), made.ID); err != nil {
			t.Fatal(err)
		}
		if off {
			// Nobody can ask that computer what it made: it waits as new work.
			s.lab.off.Store(true)
		}
		out, line := s.say(t, `{"action":"steer","machine":"`+on+`","agent_id":"`+said+`","prompt":"make it green too"}`)
		if strings.Contains(line, "FAILED") {
			t.Fatal(off, out, line)
		}
		if off {
			s.lab.off.Store(false)
			s.back(t)
		}
		a := agents(t, s.lab)
		knows := "The cart has a button"
		if off && !byName {
			knows = "green"
		}
		if len(a) != 1 || !strings.Contains(a[0].LastUserInput, knows) || byName && a[0].Name != "cart fixer" {
			t.Fatalf("off=%v: it was not told %q: %s %+v", off, knows, line, a)
		}
		if here := agents(t, s.pc); len(here) != 0 {
			t.Errorf("off=%v: also here: %+v", off, here)
		}
	}
}
