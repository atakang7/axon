package control

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/state"
)

func TestALimitSaysWhenItEnds(t *testing.T) {
	now := time.Date(2026, 9, 30, 14, 0, 0, 0, time.UTC) // a Wednesday
	day := func(d, h, m int) time.Time { return time.Date(2026, 9, d, h, m, 1, 0, time.UTC) }
	for why, want := range map[string]time.Time{
		"claude: You've hit your limit · resets 3pm (UTC)":                   day(30, 15, 0),
		"You've hit your limit · resets 1:15pm (UTC)":                        day(31, 13, 15),
		"You've hit your limit · resets 1:45pm (UTC)":                        now.Add(limitAgain), // just now
		"You've hit your limit · resets 12am (UTC)":                          day(31, 0, 0),
		"You've hit your weekly limit · resets Oct 5, 3pm (UTC)":             day(35, 15, 0),
		"You've hit your weekly limit · resets Oct 5 at 3:15pm (UTC)":        day(35, 15, 15),
		"weekly limit reached, resets Mon 9:00 AM":                           day(35, 9, 0),
		"Claude AI usage limit reached|1790784000":                           time.Unix(1790784001, 0).UTC(),
		"You've hit your usage limit. Try again in 1 day 4 hours 5 minutes.": day(31, 18, 5),
		"Rate limit reached. Please try again in 1h30m":                      day(30, 15, 30),
		"Rate limit reached. Please try again in 20s.":                       now.Add(21 * time.Second),
		"You've hit your usage limit. Try again at 3:05 PM.":                 day(30, 15, 5),
		"You've hit your usage limit. Try again at Oct 5th, 2026 3:05 PM.":   day(35, 15, 5),
		"quota exceeded, retry after 2 hours":                                day(30, 16, 0),
		"limit resets at 2026-09-30T18:00:00Z":                               day(30, 18, 0),
		"limit resets at 9pm (Nowhere/Land)":                                 day(30, 21, 0),

		"You have hit your usage limit":               {},
		"no space left, try again at 3pm":             {},
		"limit reached, try again 3 times":            {},
		"Claude AI usage limit reached|1590784000":    {},
		"limit reached, try again in 90 days":         {},
		"rate limit exceeded; resets 25:00 or 13pm":   {},
		"claude: Invalid API key · Please run /login": {},
	} {
		if got := limitEnds(why, now); !got.Equal(want) {
			t.Errorf("%q ends at %v, want %v", why, got, want)
		}
	}
}

func TestAMomentIsSaidLikeAPersonWould(t *testing.T) {
	now := time.Date(2026, 9, 30, 23, 0, 0, 0, time.UTC)
	for d, want := range map[time.Duration]string{
		10 * time.Second: "in a moment", 30 * time.Minute: "at 23:30", 2 * time.Hour: "tomorrow at 01:00",
		5 * 24 * time.Hour: "on Monday at 23:00", 9 * 24 * time.Hour: "on 9 October at 23:00",
	} {
		if got := moment(now.Add(d), now); got != want {
			t.Errorf("%v is %q, want %q", d, got, want)
		}
	}
}

func TestOnlyAPlainNoDeclines(t *testing.T) {
	for _, s := range []string{"no", "No, thanks.", "not now", "leave it", "don't", "hayır", "HAYIR", "BIRAK", "Never mind"} {
		if !plainNo(s) {
			t.Errorf("%q does not decline", s)
		}
	}
	for _, s := range []string{"", "now", "it", "no, make it blue", "yes", "stop the server first"} {
		if plainNo(s) {
			t.Errorf("%q declines", s)
		}
	}
}

// limited is a Manager whose worker is at its limit until told otherwise.
func limited(t *testing.T, free *atomic.Bool, saw chan string, crew ...string) *Manager {
	t.Helper()
	m := NewManager("pc", func(_ context.Context, spec SpawnSpec, _ string) (WorkerHandle, error) {
		return sayer(func(p string) (string, error) {
			if spec.Runner == "claude" && !free.Load() {
				return "", errors.New("claude: You've hit your limit, try again in 2 hours")
			}
			saw <- spec.Runner + ": " + p
			return "done", nil
		}), nil
	})
	m.SetRunners(who(crew...))
	return m
}

type sayer func(string) (string, error)

func (s sayer) Step(_ context.Context, p string, _ func(string)) (string, error) { return s(p) }
func (s sayer) Close() error                                                     { return nil }
func (s sayer) PID() int                                                         { return 1 }
func (s sayer) Configure(ConfigPatch) error                                      { return nil }

func onlyCard(t *testing.T, m *Manager) WorkCard {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if cards, _ := m.ListCards(context.Background(), false); len(cards) > 0 {
			m.persist() // it is in the list just before it is saved, and announced only then
			return cards[0]
		}
	}
	t.Fatal("the user is told nothing")
	return WorkCard{}
}

// The user hears once when it goes on, and need not come back, also when the
// computer was off meanwhile.
func TestWorkGoesOnByItselfWhenTheLimitEnds(t *testing.T) {
	for _, restart := range []bool{false, true} {
		dir, free, saw := t.TempDir(), &atomic.Bool{}, make(chan string, 9)
		t.Cleanup(func() { // the manager from before the restart may still be writing
			for end := time.Now().Add(5 * time.Second); os.RemoveAll(dir) != nil && time.Now().Before(end); {
				time.Sleep(10 * time.Millisecond)
			}
		})
		open := func() *Manager {
			m := limited(t, free, saw, "claude")
			st, err := state.Open(filepath.Join(dir, "s"))
			if err == nil {
				err = m.EnablePersistence(st)
			}
			if err != nil {
				t.Fatal(err)
			}
			return m
		}
		m := open()
		st := rest(t, m, picked(t, m, SpawnSpec{Name: "a", Runner: "claude", InitialPrompt: "open the shop"}).ID)
		if c := onlyCard(t, m); !strings.HasPrefix(c.Headline, "Claude reached its limit. It goes on by itself ") || c.Question != "" {
			t.Errorf("the user is told %+v", c)
		}
		if d := time.Until(st.GoesOn); d < 119*time.Minute || d > 121*time.Minute {
			t.Errorf("it goes on in %v", d)
		}
		free.Store(true)
		if err := m.GoOnAt(st.ID, time.Now().Add(300*time.Millisecond), ""); err != nil {
			t.Fatal(err)
		}
		if restart {
			m = open()
			m.WaitForLimits()
		}
		select {
		case p := <-saw:
			if !strings.Contains(p, "open the shop") {
				t.Errorf("it goes on without knowing with what: %q", p)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("it never went on")
		}
		if st = rest(t, m, st.ID); st.Status != StatusIdle || !st.GoesOn.IsZero() {
			t.Errorf("%+v", st)
		}
		_ = m.Stop(context.Background(), "all")
	}
}

// A limit of seconds is nothing to tell anybody, unless it never ends.
func TestAShortLimitIsWaitedOutInSilence(t *testing.T) {
	for _, times := range []int{2, 99} {
		n := 0
		m := NewManager("pc", func(context.Context, SpawnSpec, string) (WorkerHandle, error) {
			return sayer(func(string) (string, error) {
				if n++; n <= times {
					return "", errors.New("Rate limit reached. Please try again in 20ms.")
				}
				return "done", nil
			}), nil
		})
		m.SetRunners(who("claude"))
		st := rest(t, m, picked(t, m, SpawnSpec{Name: "a", Runner: "claude", InitialPrompt: "x"}).ID)
		if times == 2 && (st.Status != StatusIdle || st.LastReply != "done") {
			t.Errorf("%+v", st)
		}
		if times == 99 && (st.Status != StatusError || n != limitTimes+1) {
			t.Errorf("after %d tries %+v", n, st)
		}
		_ = m.Stop(context.Background(), "all")
	}
}

// Whatever the user says about it counts more than the plan to go on.
func TestTheUserDecidesWhileALimitLasts(t *testing.T) {
	for say, want := range map[string]string{"yes": "axon", "no, leave it": "", "stop": ""} {
		free, saw := &atomic.Bool{}, make(chan string, 9)
		m := limited(t, free, saw, "claude", "axon")
		st := rest(t, m, picked(t, m, SpawnSpec{Name: "a", Runner: "claude", InitialPrompt: "open the shop"}).ID)
		c := onlyCard(t, m)
		if c.Question != "Shall Axon carry on instead?" {
			t.Errorf("no way on is offered: %+v", c)
		}
		if err := m.GoOnAt(st.ID, time.Now().Add(400*time.Millisecond), ""); err != nil {
			t.Fatal(err)
		}
		free.Store(true)
		r := CardReply{Text: say}
		if say == "stop" {
			r = CardReply{Action: say}
		}
		if _, err := m.ReplyCard(context.Background(), c.ID, r); err != nil {
			t.Fatal(err)
		}
		time.Sleep(700 * time.Millisecond)
		got := ""
		if len(saw) > 0 {
			got, _, _ = strings.Cut(<-saw, ":")
		}
		if got != want || len(saw) > 0 {
			t.Errorf("after %q %q worked, and %d more times", say, got, len(saw))
		}
		_ = m.Stop(context.Background(), "all")
	}
}

// Nobody is given work before their limit ends, however long, nor is anybody
// kept from it after that.
func TestAWorkerRestsUntilItsLimitEnds(t *testing.T) {
	now := time.Now()
	jobs := []Job{{Runner: "a", Failed: "limit", At: now.Add(-time.Hour), Until: now.Add(time.Hour)}, {Runner: "b", Failed: "limit", At: now.Add(-time.Minute), Until: now.Add(-time.Second)}}
	if a, b := rests(jobs, "a", now), rests(jobs, "b", now); a.until.IsZero() || !b.until.IsZero() {
		t.Errorf("a rests until %v, b until %v", a.until, b.until)
	}
}

// Signing in is all the user has to do: the work that waited for it goes on.
func TestWorkGoesOnOnceTheUserSignedIn(t *testing.T) {
	goesOnOnceItWorks(t, fmt.Errorf("Claude %w. Sign in there", ErrSignedOut),
		"Claude is signed out on this computer. Sign in there. It goes on by itself once you have.")
}

// A model that is overloaded for an hour costs the user nothing but the hour.
func TestWorkGoesOnOnceTheModelAnswers(t *testing.T) {
	goesOnOnceItWorks(t, errors.New(`claude: API Error: 529 {"type":"error","error":{"type":"overloaded_error"}}`),
		"Claude's model isn't answering right now. It goes on by itself once it does.")
}

func TestOnlyTroubleWithTheModelIsWaitedFor(t *testing.T) {
	for why, want := range map[string]bool{
		"claude: API Error: Repeated 529 Overloaded errors":                        true,
		"API error 503: provider stream error: no provider":                        true,
		"API error 429: slow down":                                                 true,
		"codex: exceeded retry limit, last status: 503 Service Unavailable":        true,
		"codex: We're currently experiencing high demand, which may cause errors.": true,
		"API error 400: the prompt is too long":                                    false,
		"claude: the shop's API answers 500 and I could not find out why":          false,
		"claude: the overloaded function add takes 529 forms":                      false,
	} {
		if swamped.MatchString(why) != want {
			t.Errorf("%q: %v", why, !want)
		}
	}
}

func goesOnOnceItWorks(t *testing.T, cause error, told string) {
	t.Helper()
	for _, restart := range []bool{false, true} {
		dir, in := t.TempDir(), &atomic.Bool{}
		var tries, opened atomic.Int32
		saw := make(chan string, 99)
		open := func() *Manager {
			nth := opened.Add(1)
			m := NewManager("pc", func(_ context.Context, spec SpawnSpec, _ string) (WorkerHandle, error) {
				return sayer(func(p string) (string, error) {
					if nth != opened.Load() { // from before the restart
						return "", cause
					}
					if !in.Load() && spec.Runner == "claude" {
						tries.Add(1)
						return "", cause
					}
					saw <- spec.Runner + ": " + p
					return "done", nil
				}), nil
			})
			m.signInFirst = 20 * time.Millisecond
			m.SetRunners(who("claude", "axon"))
			st, err := state.Open(filepath.Join(dir, "s"))
			if err == nil {
				err = m.EnablePersistence(st)
			}
			if err != nil {
				t.Fatal(err)
			}
			return m
		}
		m := open()
		st := rest(t, m, picked(t, m, SpawnSpec{Name: "a", Runner: "claude", InitialPrompt: "open the shop"}).ID)
		c := onlyCard(t, m)
		if c.Headline != told || c.Question != "Shall Axon carry on instead?" {
			t.Errorf("the user is told %+v", c)
		}
		if restart {
			m = open()
			m.WaitForLimits()
		}
		for n, end := tries.Load(), time.Now().Add(5*time.Second); tries.Load() < n+3 && time.Now().Before(end); {
			time.Sleep(5 * time.Millisecond)
		}
		if cards, _ := m.ListCards(context.Background(), true); len(cards) != 1 {
			t.Errorf("looking whether it works again told the user %d things", len(cards))
		}
		in.Store(true)
		for work := ""; !strings.Contains(work, "open the shop"); {
			select {
			case work = <-saw:
				if !strings.HasPrefix(work, "claude: ") {
					t.Errorf("somebody else was asked: %q", work)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("it never went on")
			}
		}
		if st = rest(t, m, st.ID); st.Status != StatusIdle || st.SignIn != "" || !st.GoesOn.IsZero() {
			t.Errorf("%+v", st)
		}
		_ = m.Stop(context.Background(), "all")
	}
}
