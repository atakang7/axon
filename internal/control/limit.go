package control

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/letters"
)

// A worker that used up what its plan allows usually says when that is over.
// Axon waits for that time and goes on by itself. The time is the clock's, so a
// computer that slept or restarted meanwhile is no matter.

const (
	limitLook = 30 * time.Second // how often a waiting agent looks at the clock
	limitFar  = 35 * 24 * time.Hour
	// A limit that should have ended just now is asked again after this long.
	limitAgain = 10 * time.Minute
	limitLate  = 30 * time.Minute
	// A limit this short is waited out without a word, but not again and again.
	limitShort = 90 * time.Second
	limitTimes = 3
	// Work for a worker that is signed out, or whose model does not answer, is
	// tried, and told, again after this long. Whether it can work is looked at
	// from signInFirst on, ever less often until signInMost: asking one that
	// cannot costs nothing.
	signInAgain = 3 * 24 * time.Hour
	signInFirst = 10 * time.Second
	signInMost  = 2 * time.Minute
)

// ErrSignedOut marks what only the user can put right, by signing in to the
// worker on its computer.
var ErrSignedOut = errors.New("is signed out on this computer")

// swamped is how workers say that their model's servers are overloaded or
// broken, after they tried for minutes: nothing is wrong with the work.
var swamped = regexp.MustCompile(`(?i)\bapi error:?\s*\(?(429|5\d\d)\b|\blast status:?\s*(429|5\d\d)\b|\brepeated 5\d\d\b|overloaded_error|\b529 overloaded|servers? (is|are) (currently )?overloaded|(currently )?experiencing high demand|model is at capacity`)

var (
	limitWord  = regexp.MustCompile(`(?i)limit|quota`)
	limitUnix  = regexp.MustCompile(`\|(\d{10})\b`)
	limitISO   = regexp.MustCompile(`\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?(?:Z|[+-]\d\d:\d\d)`)
	limitPart  = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)\s*(ms|d|h|m|s)[a-z]*`)
	limitIn    = regexp.MustCompile(`(?i)\b(?:resets?|again|retry|available)\s+(?:in|after)\s+((?:(?:and\s+)?\d+(?:\.\d+)?\s*(?:days?|d|hours?|hrs?|h|minutes?|mins?|ms|m|seconds?|secs?|s)[\s,]*)+)`)
	limitClock = regexp.MustCompile(`(?i)\b(?:resets?|again|until|available)\s*(?:at|on|by)?\s+(?:([a-z]{3})[a-z]*\.?(?:\s+(\d{1,2})(?:st|nd|rd|th)?)?(?:,?\s+(\d{4}))?,?\s+(?:at\s+)?)?(\d{1,2})(?::(\d\d))?\s*(am|pm)?\b(?:\s*\(([A-Za-z0-9_/+-]+)\))?`)
)

// limitEnds reads from a worker's own words when it can work again. It is zero
// when they do not say, or are about something else.
func limitEnds(why string, now time.Time) time.Time {
	if !limitWord.MatchString(why) {
		return time.Time{}
	}
	now = now.Round(0) // the clock on the wall, which goes on while the computer sleeps
	at := time.Time{}
	if g := limitUnix.FindStringSubmatch(why); g != nil {
		n, _ := strconv.ParseInt(g[1], 10, 64)
		at = time.Unix(n, 0)
	} else if s := limitISO.FindString(why); s != "" {
		at, _ = time.Parse(time.RFC3339Nano, s)
	} else if g := limitIn.FindStringSubmatch(why); g != nil {
		d := time.Duration(0)
		for _, p := range limitPart.FindAllStringSubmatch(g[1], -1) {
			n, _ := strconv.ParseFloat(p[1], 64)
			unit := map[string]time.Duration{"d": 24 * time.Hour, "h": time.Hour, "m": time.Minute, "s": time.Second, "ms": time.Millisecond}[strings.ToLower(p[2])]
			d += time.Duration(n * float64(unit))
		}
		at = now.Add(d)
	} else if g := limitClock.FindStringSubmatch(why); g != nil {
		at = clockTime(g, now)
	}
	switch {
	case at.IsZero(), at.Before(now.Add(-limitLate)), at.After(now.Add(limitFar)):
		return time.Time{}
	case !at.After(now):
		return now.Add(limitAgain)
	}
	return at.Add(time.Second).In(now.Location())
}

// clockTime is the next time that "Oct 5, 3:05pm (UTC)" comes; g is what
// limitClock found.
func clockTime(g []string, now time.Time) time.Time {
	word, day, year, zone := strings.ToLower(g[1]), g[2], g[3], g[7]
	hour, _ := strconv.Atoi(g[4])
	minute, _ := strconv.Atoi(g[5])
	switch half := strings.ToLower(g[6]); {
	case half == "" && g[5] == "", half != "" && (hour < 1 || hour > 12), hour > 23, minute > 59:
		return time.Time{} // a number, but no time
	case half != "":
		hour %= 12
		if half == "pm" {
			hour += 12
		}
	}
	if zone != "" {
		if loc, err := time.LoadLocation(zone); err == nil {
			now = now.In(loc)
		}
	}
	on := func(y int, m time.Month, d int) time.Time {
		return time.Date(y, m, d, hour, minute, 0, 0, now.Location())
	}
	y, m, d := now.Date()
	gone := now.Add(-limitLate)
	if day != "" {
		n, _ := strconv.Atoi(day)
		for month := time.January; month <= time.December; month++ {
			if strings.ToLower(month.String()[:3]) != word {
				continue
			}
			if year != "" {
				y, _ = strconv.Atoi(year)
			} else if on(y, month, n).Before(gone) {
				y++
			}
			return on(y, month, n)
		}
		return time.Time{}
	}
	if word == "tom" { // tomorrow
		return on(y, m, d+1)
	}
	for ahead := range 8 {
		at := on(y, m, d+ahead)
		if !at.Before(gone) && (word == "" || strings.ToLower(at.Weekday().String()[:3]) == word) {
			return at
		}
	}
	return time.Time{}
}

// Waits says why an agent rests and when it goes on by itself. It is "" for one
// that does not wait for its limit to end, or for the user to sign in.
func (st AgentState) Waits(files string) string {
	if st.GoesOn.IsZero() || st.Runner == "" {
		return ""
	}
	if st.SignIn != "" {
		if files != "" {
			files = "It stopped" + files + ": "
		}
		if swamped.MatchString(st.LastError) {
			return files + called(st.Runner) + "'s model isn't answering right now. It goes on by itself once it does."
		}
		return files + st.LastError + ". It goes on by itself once you have."
	}
	return fmt.Sprintf("%s reached its limit%s. It goes on by itself %s.", called(st.Runner), files, moment(st.GoesOn, time.Now()))
}

// LimitOver is whether the time that the agent's worker waited for has come.
func (st AgentState) LimitOver() bool {
	return !st.GoesOn.IsZero() && !time.Now().Round(0).Before(st.GoesOn)
}

func called(runner string) string { return strings.ToUpper(runner[:1]) + runner[1:] }

// moment is how one says when something happens.
func moment(at, now time.Time) string {
	at = at.In(now.Location())
	day := func(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), t.Day(), 12, 0, 0, 0, time.UTC) }
	switch days := int(day(at).Sub(day(now)).Hours() / 24); {
	case at.Sub(now) < time.Minute:
		return "in a moment"
	case days <= 0:
		return at.Format("at 15:04")
	case days == 1:
		return at.Format("tomorrow at 15:04")
	case days < 7:
		return at.Format("on Monday at 15:04")
	}
	return at.Format("on 2 January at 15:04")
}

// GoOnAt has an agent go on with its last work at a time, unless something
// happens with it before that, or as soon as the user signed in to a runner.
func (m *Manager) GoOnAt(agentID string, at time.Time, signIn string) error {
	w, err := m.resolve(agentID)
	if err != nil {
		return err
	}
	w.mu.Lock()
	w.state.GoesOn, w.state.SignIn = at.Round(0), signIn
	w.waits++
	nth := w.waits
	w.mu.Unlock()
	m.persist()
	go m.awaitLimit(w, nth)
	return nil
}

// WaitForLimits takes up the waits that a restart ended. Call it once
// everything that agents go on with is in place.
func (m *Manager) WaitForLimits() {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, w := range m.workers {
		w.mu.Lock()
		if !w.state.GoesOn.IsZero() {
			w.waits++
			go m.awaitLimit(w, w.waits)
		}
		w.mu.Unlock()
	}
}

func (m *Manager) awaitLimit(w *managedWorker, nth int) {
	for look := m.signInFirst; ; look = min(look*3/2, signInMost) {
		w.mu.Lock()
		st, over := w.state, w.stopped || w.waits != nth || w.state.GoesOn.IsZero()
		w.mu.Unlock()
		if over {
			return
		}
		if st.LimitOver() {
			if _, err := m.Send(context.Background(), st.ID, SendRequest{Prompt: "Go on."}); err != nil {
				m.leaveIt(st.ID)
				m.tellFailed(w, err)
			}
			return
		}
		pause := limitLook
		if st.SignIn != "" {
			pause = look
		}
		select {
		case <-w.done:
			return
		case <-time.After(min(pause, time.Until(st.GoesOn))):
		}
		if st.SignIn != "" && m.signedIn(st) {
			w.mu.Lock()
			if w.waits == nth && !w.state.GoesOn.IsZero() {
				w.state.GoesOn = time.Now().Round(0)
			}
			w.mu.Unlock()
		}
	}
}

// signedIn is whether the runner that an agent waits for can be used again:
// the user signed in, or its model answers.
// Only a real answer says so: a sign-in that ran out still looks like one.
func (m *Manager) signedIn(st AgentState) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	h, err := m.factory(ctx, SpawnSpec{Name: st.Name, Runner: st.SignIn, Model: st.Model, Cwd: st.Cwd, Look: true, Try: true}.Normalize(),
		fmt.Sprintf("worker-%d-%d", time.Now().UnixNano(), m.seq.Add(1)))
	if err != nil {
		return false
	}
	defer func() { _ = h.Close() }()
	if l, ok := h.(Looker); ok {
		l.Look(true)
	}
	_, err = h.Step(ctx, "Answer with the word ok and do nothing else.", func(string) {})
	return ctx.Err() == nil && !errors.Is(err, ErrSignedOut) && (err == nil || !swamped.MatchString(err.Error()))
}

// leaveIt has a failed agent wait for nothing any more.
func (m *Manager) leaveIt(agentID string) {
	w, err := m.resolve(agentID)
	if err != nil {
		return
	}
	w.mu.Lock()
	w.state.GoesOn, w.state.SignIn, w.state.Instead = time.Time{}, "", ""
	w.waits++
	w.mu.Unlock()
	m.persist()
}

// plainNo is whether the words only decline.
func plainNo(s string) bool {
	s = strings.NewReplacer(",", " ", ".", " ", "!", " ", "'", "", "’", "").Replace(letters.Lower(s))
	words := strings.Fields(strings.ReplaceAll(s, "not now", "no"))
	for _, w := range words {
		if !noWords[w] && !noMore[w] {
			return false
		}
	}
	return len(words) > 0 && noWords[words[0]]
}

var (
	noWords = map[string]bool{
		"no": true, "nope": true, "dont": true, "leave": true, "stop": true, "forget": true, "cancel": true, "never": true,
		"hayir": true, "birak": true, "dur": true, "kalsin": true, "istemiyorum": true, "vazgeç": true, "iptal": true,
	}
	noMore = map[string]bool{"it": true, "that": true, "thanks": true, "thank": true, "you": true, "mind": true}
)
