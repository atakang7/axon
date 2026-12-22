package voice

import (
	"encoding/json"
	"sort"
	"strings"
	"time"
)

// Take is this machine's memory for the user's other ones.
func (m *CompanionMemory) Take() (json.RawMessage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.freshLocked()
	return json.Marshal(m.memoryState)
}

// Merge takes in what was said to Axon on another machine, so that it is one
// conversation wherever it goes on.
func (m *CompanionMemory) Merge(_ string, theirs json.RawMessage) error {
	var o memoryState
	if err := json.Unmarshal(theirs, &o); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.freshLocked()
	was, _ := json.Marshal(m.memoryState)
	m.memoryState = together(m.memoryState, o)
	if now, _ := json.Marshal(m.memoryState); string(now) != string(was) {
		m.saveLocked()
	}
	return nil
}

func together(a, b memoryState) memoryState {
	// later decides between two values: the same way on both machines.
	later := func(x, y time.Time, sx, sy string) bool { return y.After(x) || (y.Equal(x) && sy > sx) }
	out := a
	if later(a.FoldedTo, b.FoldedTo, a.Digest, b.Digest) {
		out.Digest, out.FoldedTo = b.Digest, b.FoldedTo
	}
	if later(a.MoodAt, b.MoodAt, a.Mood, b.Mood) {
		out.Mood, out.Energy, out.Intensity, out.MoodAt = b.Mood, b.Energy, b.Intensity, b.MoodAt
	}
	if b.LastSpoke.After(a.LastSpoke) {
		out.LastSpoke, out.SessionStart = b.LastSpoke, b.SessionStart
	}

	type turn struct {
		at            int64
		speaker, text string
	}
	seen := map[turn]bool{}
	var turns []TurnEntry
	for _, list := range [][]TurnEntry{a.PendingFold, a.Turns, b.PendingFold, b.Turns} {
		for _, t := range list {
			k := turn{t.At.UnixNano(), t.Speaker, t.Text}
			if !seen[k] && t.At.After(out.FoldedTo) {
				seen[k] = true
				t.At = t.At.Round(0)
				turns = append(turns, t)
			}
		}
	}
	sort.SliceStable(turns, func(i, j int) bool {
		if !turns[i].At.Equal(turns[j].At) {
			return turns[i].At.Before(turns[j].At)
		}
		return turns[i].Speaker+turns[i].Text > turns[j].Speaker+turns[j].Text // the user first
	})
	out.Turns, out.PendingFold = turns, nil
	out.spill()

	known := map[string]bool{}
	for _, f := range out.Facts {
		known[strings.ToLower(strings.TrimSpace(f))] = true
	}
	facts := append([]string(nil), out.Facts...)
	for _, f := range b.Facts {
		if k := strings.ToLower(strings.TrimSpace(f)); !known[k] && len(facts) < coreFactsCap {
			known[k] = true
			facts = append(facts, f)
		}
	}
	out.Facts = facts
	return out
}
