package control

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func who(names ...string) func() []string { return func() []string { return names } }

func yes(b bool) *bool { return &b }

func past(runner, about0 string, right bool, took time.Duration, cost float64) Job {
	return Job{Agent: "a", Runner: runner, About: about(about0), Right: yes(right), Took: took, Cost: cost, At: time.Now()}
}

// crew is a Manager whose workers fail as told, or never open.
func crew(t *testing.T, broken map[string]string, names ...string) *Manager {
	t.Helper()
	m := NewManager("pc", func(_ context.Context, spec SpawnSpec, session string) (WorkerHandle, error) {
		if broken[spec.Runner] == "open" {
			return nil, errors.New("not signed in")
		}
		f := &fakeWorker{pid: 1, sessionID: session, cfg: spec, stepDelay: time.Millisecond}
		if broken[spec.Runner] == "step" {
			f.failOn = "shop"
		}
		return f, nil
	})
	m.SetRunners(who(names...))
	return m
}

func rest(t *testing.T, m *Manager, id string) AgentState {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		st, err := m.Get(context.Background(), id)
		if err == nil && st.Turn > 0 && (st.Status == StatusIdle || st.Status == StatusError) {
			return st
		}
	}
	t.Fatal("the agent never came to rest")
	return AgentState{}
}

func picked(t *testing.T, m *Manager, spec SpawnSpec) AgentState {
	t.Helper()
	st, err := m.Spawn(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestTheWorkerIsChosenByWhatItDid(t *testing.T) {
	m := crew(t, nil, "axon", "newcomer")
	if st := picked(t, m, SpawnSpec{Name: "a", Project: "shop"}); st.Runner != "axon" {
		t.Fatalf("nothing on record: %s", st.Runner)
	}
	for range 4 {
		m.record.add(past("axon", "fix the login page of the shop", false, time.Minute, 0))
		m.record.add(past("axon", "write a poem about winter", true, time.Minute, 0))
	}
	if st := picked(t, m, SpawnSpec{Name: "b", InitialPrompt: "the login page is broken again"}); st.Runner != "newcomer" || st.Why == "" {
		t.Errorf("bad at this kind of work, but got it: %s (%s)", st.Runner, st.Why)
	}
	if st := picked(t, m, SpawnSpec{Name: "c", InitialPrompt: "another poem about winter"}); st.Runner != "axon" {
		t.Errorf("good at this kind of work, but %s got it (%s)", st.Runner, st.Why)
	}
	if st := picked(t, m, SpawnSpec{Name: "d", Runner: "axon", InitialPrompt: "the login page is broken again"}); st.Runner != "axon" || st.Why != "" {
		t.Errorf("the user named axon and got %s", st.Runner)
	}
}

func TestOldFailuresFade(t *testing.T) {
	m := crew(t, nil, "axon", "other")
	for range 5 {
		j := past("axon", "fix the login page", false, time.Minute, 0)
		j.At = time.Now().Add(-300 * 24 * time.Hour)
		m.record.add(j)
	}
	if st := picked(t, m, SpawnSpec{Name: "a", InitialPrompt: "fix the login page"}); st.Runner != "axon" {
		t.Errorf("held against it for ever: %s (%s)", st.Runner, st.Why)
	}
}

func TestAmongEqualsTheQuickerOrCheaperOne(t *testing.T) {
	m := crew(t, nil, "axon", "quick", "cheap")
	for range 5 {
		m.record.add(past("axon", "tidy the garden app", true, 10*time.Minute, 1))
		m.record.add(past("quick", "tidy the garden app", true, time.Minute, 2))
		m.record.add(past("cheap", "tidy the garden app", true, 9*time.Minute, .01))
	}
	for want, name := range map[string]string{"fast": "quick", "cheap": "cheap"} {
		if st := picked(t, m, SpawnSpec{Name: want, Want: want, InitialPrompt: "tidy the garden app"}); st.Runner != name {
			t.Errorf("%s: %s", want, st.Runner)
		}
	}
}

func TestAnotherWorkerCarriesOnUnderTheSameName(t *testing.T) {
	for how := range map[string]bool{"step": true, "open": true} {
		m := crew(t, map[string]string{"axon": how}, "axon", "other")
		ctx, cancel := context.WithCancel(context.Background())
		events, _ := m.Subscribe(ctx)
		st := picked(t, m, SpawnSpec{Name: "a", InitialPrompt: "paint the blue door"})
		if how == "step" {
			rest(t, m, st.ID)
			if _, err := m.Send(ctx, st.ID, SendRequest{Prompt: "open the shop"}); err != nil {
				t.Fatal(err)
			}
			for end := time.Now().Add(5 * time.Second); st.Runner == "axon" && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
				st, _ = m.Get(ctx, st.ID)
			}
			time.Sleep(20 * time.Millisecond)
		}
		id := st.ID
		if st = rest(t, m, id); st.Runner != "other" || st.Status != StatusIdle {
			t.Errorf("%s: %+v", how, st)
		}
		got, _ := m.Record(ctx, "")
		if got[0].Failed != 1 || got[0].Resting == nil || got[0].Why == "" {
			t.Errorf("%s: %+v", how, got[0])
		}
		if next := picked(t, m, SpawnSpec{Name: "b"}); next.Runner != "other" {
			t.Errorf("%s: %s cannot work now, but was given more", how, next.Runner)
		}
		cancel()
		for e := range events {
			if e.Kind == EventAgentError {
				t.Errorf("%s: the user hears of it: %+v", how, e)
			}
		}
	}
}

func TestANamedWorkerIsNeverSwapped(t *testing.T) {
	m := crew(t, map[string]string{"axon": "step"}, "axon", "other")
	st := picked(t, m, SpawnSpec{Name: "a", Runner: "axon", InitialPrompt: "open the shop"})
	if st = rest(t, m, st.ID); st.Runner != "axon" || st.Status != StatusError {
		t.Errorf("%+v", st)
	}
}

// It is offered, and a plain yes is enough. Nobody else being there, the same
// one can only try again.
func TestANamedWorkerIsSwappedOnAYes(t *testing.T) {
	for _, c := range []struct {
		crew          []string
		asks, say, by string
	}{
		{[]string{"axon", "other"}, "Shall Other carry on instead?", "yes", "other"},
		{[]string{"axon", "other"}, "Shall Other carry on instead?", "no, wait until tomorrow", "axon"},
		{[]string{"axon"}, "Shall I try again?", "yes", "axon"},
	} {
		m := crew(t, map[string]string{"axon": "step"}, c.crew...)
		st := picked(t, m, SpawnSpec{Name: "a", Runner: "axon", InitialPrompt: "open the shop"})
		var card WorkCard
		for end := time.Now().Add(5 * time.Second); card.ID == "" && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			if cards, _ := m.ListCards(context.Background(), false); len(cards) > 0 {
				card = cards[0]
			}
		}
		if card.Kind != CardError || card.Question != c.asks || !strings.HasPrefix(card.Headline, "It stopped: ") {
			t.Fatalf("%v: %+v", c, card)
		}
		if _, err := m.ReplyCard(context.Background(), card.ID, CardReply{Text: c.say}); err != nil {
			t.Fatal(err)
		}
		for end := time.Now().Add(5 * time.Second); st.Turn < 2 && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			st, _ = m.Get(context.Background(), st.ID)
		}
		if st = rest(t, m, st.ID); st.Runner != c.by || (st.Status == StatusError) != (c.by == "axon") {
			t.Errorf("%v: %+v", c, st)
		}
		if h, ok := m.workers[st.ID].handle.(*fakeWorker); ok && c.by == "other" && !strings.Contains(strings.Join(h.promptsSeen, "|"), "open the shop") {
			t.Errorf("the new worker was not told the work: %q", h.promptsSeen)
		}
	}
}

func TestWhatTheUserSaysCorrectsTheRecord(t *testing.T) {
	file := filepath.Join(t.TempDir(), "record.json")
	m := crew(t, nil, "axon")
	m.KeepRecord(file)
	ctx := context.Background()
	st := rest(t, m, picked(t, m, SpawnSpec{Name: "a", InitialPrompt: "open the shop"}).ID)
	card, err := m.PublishCard(ctx, WorkCard{AgentID: st.ID, Kind: CardReview, Headline: "opened", VerifyStatus: "pass"})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := m.Record(ctx, ""); got[0].Right != 1 {
		t.Fatalf("%+v", got)
	}
	if _, err := m.ReplyCard(ctx, card.ID, CardReply{Text: "it is still shut", Mode: ModeQueue, Wrong: true}); err != nil {
		t.Fatal(err)
	}
	defer func() { // the correction is work too, and noted when it is done
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			m.record.mu.Lock()
			n := len(m.record.jobs)
			m.record.mu.Unlock()
			if n == 2 {
				return
			}
		}
		t.Error("the correction was never noted")
	}()
	again := crew(t, nil, "axon")
	again.KeepRecord(file)
	if got, _ := again.Record(ctx, "shop"); got[0].Wrong != 1 || got[0].Right != 0 {
		t.Errorf("after a restart: %+v", got)
	}
}

func TestWeakWorkIsCheckedByItself(t *testing.T) {
	m := crew(t, nil, "axon")
	var got SpawnSpec
	m.SetChecked(func(_ context.Context, s SpawnSpec) (AgentState, error) { got = s; return AgentState{}, nil }, nil, nil)
	picked(t, m, SpawnSpec{Name: "a", InitialPrompt: "fix the login page"})
	if got.Check != nil {
		t.Fatal("checked with nothing on record")
	}
	for range 4 {
		m.record.add(past("axon", "fix the login page", false, time.Minute, 0))
	}
	picked(t, m, SpawnSpec{Name: "b", InitialPrompt: "fix the login page"})
	if got.Check == nil || got.Runner != "axon" || !strings.Contains(got.Why, "checked") {
		t.Errorf("%+v", got)
	}
}
