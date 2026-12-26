package voice

import (
	"cmp"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/persona"
	"github.com/atakang7/axon/v2/internal/stream"
)

const (
	maxSaidBytes  = 1200
	hotWindowCap  = 10
	coreFactsCap  = 25
	foldBatchMin  = 4
	sessionGapMax = 45 * time.Minute
	moodDecayMax  = 2 * time.Hour
	maxDigestLen  = 450
)

// TurnEntry is one timestamped spoken turn in the hot window.
type TurnEntry struct {
	At      time.Time `json:"at"`
	Speaker string    `json:"speaker"` // "User", "Axon", "Agent"
	Text    string    `json:"text"`
}

// CompanionMemory is the one conversation the user has with Axon, wherever it
// goes on. It is kept on the stream:
//
//	said/<when>/<who>  a turn, until it is folded into the digest
//	talk/digest        what was said before those
//	talk/fact/<fact>   what is worth keeping longer
//	talk/mood          how it feels right now
//	talk/since         when this sitting began
type CompanionMemory struct {
	known *stream.Stream

	mu sync.Mutex
	// foldTo is the newest turn in the last FoldPrompt: later ones are not in
	// its digest yet.
	foldTo time.Time
}

const (
	saidKey   = "said/"
	factKey   = persona.TalkFacts
	digestKey = "talk/digest"
	moodKey   = "talk/mood"
	sinceKey  = "talk/since"

	pendingCap = 30             // offline runs must not grow it forever
	goneFor    = 24 * time.Hour // a turn that comes back later is older than the digest, and goes again
)

type talkDigest struct {
	Text string    `json:"text"`
	To   time.Time `json:"to"` // turns up to here are in it
}

type talkMood struct {
	Mood      string    `json:"mood,omitempty"`      // warm, playful, sharp, dry, flirty, chill, hyped, tired
	Energy    string    `json:"energy,omitempty"`    // low, steady, high
	Intensity int       `json:"intensity,omitempty"` // 1 (light) .. 5 (deeply immersed)
	At        time.Time `json:"at"`
}

// LoadCompanionMemory is the conversation on known. dir is where an Axon
// before the stream kept it.
func LoadCompanionMemory(known *stream.Stream, dir string) *CompanionMemory {
	m := &CompanionMemory{known: known}
	known.BringOld(filepath.Join(dir, "memory.json"), m.old)
	return m
}

func (m *CompanionMemory) old(data []byte, at time.Time) (all []stream.Signal) {
	var old struct {
		talkMood
		Turns        []TurnEntry `json:"turns"`
		Digest       string      `json:"digest"`
		Facts        []string    `json:"facts"`
		PendingFold  []TurnEntry `json:"pending_fold"`
		MoodAt       time.Time   `json:"mood_at"`
		SessionStart time.Time   `json:"session_start"`
		FoldedTo     time.Time   `json:"folded_to"`
	}
	if json.Unmarshal(data, &old) != nil {
		return nil
	}
	bring := func(key string, at time.Time, v any) {
		raw, _ := json.Marshal(v)
		all = append(all, stream.Signal{Key: key, At: at.UTC().Round(0), Value: raw})
	}
	for _, t := range append(old.PendingFold, old.Turns...) {
		bring(turnKey(t.At, t.Speaker), t.At, t.Text)
	}
	gone := persona.Forgotten(m.known, time.Time{})
	for i, f := range old.Facts {
		if slices.ContainsFunc(gone, func(g string) bool { return plain(g) == plain(f) }) {
			continue
		}
		bring(factKey+plain(f), at.Add(time.Duration(i-len(old.Facts))*time.Millisecond), f)
	}
	var since talkDigest
	if m.known.Get(digestKey, &since); since.To.IsZero() { // what was summed up here is newer
		bring(digestKey, at, talkDigest{old.Digest, old.FoldedTo})
	}
	bring(sinceKey, at, old.SessionStart)
	if old.talkMood.At = old.MoodAt; old.Mood != "" {
		bring(moodKey, at, old.talkMood)
	}
	return all
}

func plain(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

func turnKey(at time.Time, speaker string) string {
	return fmt.Sprintf("%s%020d/%s", saidKey, at.UnixNano(), speaker)
}

// turns is what was said and is not in the digest, oldest first: what waits
// to be folded, and the hot window.
func (m *CompanionMemory) turns() (pending, hot []TurnEntry) {
	var d talkDigest
	m.known.Get(digestKey, &d)
	var all []TurnEntry
	for _, s := range m.known.All(saidKey) {
		when, who, _ := strings.Cut(strings.TrimPrefix(s.Key, saidKey), "/")
		n, err := strconv.ParseInt(when, 10, 64)
		t := TurnEntry{At: time.Unix(0, n), Speaker: who}
		if err == nil && t.At.After(d.To) && s.Read(&t.Text) == nil {
			all = append(all, t)
		}
	}
	all = all[max(0, len(all)-hotWindowCap-pendingCap):]
	cut := max(0, len(all)-hotWindowCap)
	return all[:cut:cut], all[cut:]
}

// facts is what is worth keeping longer, oldest first.
func (m *CompanionMemory) facts() []string {
	all := m.known.All(factKey)
	slices.SortStableFunc(all, func(a, b stream.Signal) int { return a.At.Compare(b.At) })
	var out []string
	for _, s := range all[max(0, len(all)-coreFactsCap):] {
		var f string
		if s.Read(&f) == nil {
			out = append(out, f)
		}
	}
	return out
}

// tidy forgets what turns and facts leave out.
func (m *CompanionMemory) tidy() {
	keep := map[string]bool{}
	pending, hot := m.turns()
	for _, t := range append(pending, hot...) {
		keep[turnKey(t.At, t.Speaker)] = true
	}
	for _, f := range m.facts() {
		keep[factKey+plain(f)] = true
	}
	for _, s := range append(m.known.All(saidKey), m.known.All(factKey)...) {
		if !keep[s.Key] {
			_ = m.known.Forget(s.Key, time.Now().Add(goneFor))
		}
	}
}

// Record adds one turn.
func (m *CompanionMemory) Record(now time.Time, speaker, text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if len(text) > maxSaidBytes {
		text = strings.ToValidUTF8(text[:maxSaidBytes], "") // never half a letter
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, hot := m.turns(); len(hot) == 0 || now.Sub(hot[len(hot)-1].At) > sessionGapMax {
		_ = m.known.Say(sinceKey, now.UTC().Round(0))
	}
	for len(m.known.All(turnKey(now, ""))) > 0 { // a clock that stood still
		now = now.Add(1)
	}
	_ = m.known.Say(turnKey(now, speaker), text)
	m.tidy()
}

// UpdateMood records an organic mood/energy/intensity shift from the assistant's reply.
func (m *CompanionMemory) UpdateMood(now time.Time, mood, energy string, intensity int) {
	mood, energy = plain(mood), plain(energy)
	if mood == "" && energy == "" && intensity <= 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var is talkMood
	m.known.Get(moodKey, &is)
	if mood != "" {
		if mood == is.Mood && intensity <= 0 {
			is.Intensity++
		}
		is.Mood = mood
	}
	if energy != "" {
		is.Energy = energy
	}
	if intensity > 0 {
		is.Intensity = intensity
	}
	is.Intensity = min(max(is.Intensity, 1), 5)
	is.At = now.UTC().Round(0)
	_ = m.known.Say(moodKey, is)
}

// CoolMood steps the depth down on a practical or neutral turn, so a deep
// conversation never drags into everyday commands.
func (m *CompanionMemory) CoolMood(now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var is talkMood
	if !m.known.Get(moodKey, &is) || is.Mood == "" || now.Sub(is.At) > moodDecayMax {
		return // already at rest
	}
	if is.Intensity--; is.Intensity <= 1 {
		is = talkMood{} // back to what the time of day suggests
	}
	is.At = now.UTC().Round(0)
	_ = m.known.Say(moodKey, is)
}

// EffectiveMood returns the current mood, energy, and intensity, gently decaying
// back to a natural time-of-day baseline after idle hours.
func (m *CompanionMemory) EffectiveMood(now time.Time) (mood, energy string, intensity int) {
	baseMood, baseEnergy := timeOfDayBaseline(now)
	var is talkMood
	if !m.known.Get(moodKey, &is) || is.Mood == "" || now.Sub(is.At) > moodDecayMax {
		return baseMood, baseEnergy, 1
	}
	return is.Mood, cmp.Or(is.Energy, baseEnergy), max(is.Intensity, 1)
}

// RecentTurns is the hot window, for multi-turn message construction.
func (m *CompanionMemory) RecentTurns() []TurnEntry {
	_, hot := m.turns()
	return hot
}

// FormatContext renders Time, Organic Mood, Core Memory, Recent Digest, and
// Hot Window into a compact ~250-350 token prompt block.
func (m *CompanionMemory) FormatContext(now time.Time) string {
	mood, energy, intensity := m.EffectiveMood(now)

	facts := m.facts()
	var digest talkDigest
	m.known.Get(digestKey, &digest)
	var lastSpoke, sessStart time.Time
	m.known.Get(sinceKey, &sessStart)
	// What waits to be folded is in no digest yet: without it, Axon would not
	// know what was said a dozen turns ago.
	turns, hot := m.turns()
	turns = append(turns, hot...)
	if len(turns) > 0 {
		lastSpoke = turns[len(turns)-1].At
	}

	var b strings.Builder
	// 1. Time & Gap Awareness
	fmt.Fprintf(&b, "Now: %s (%s)", now.Format("Mon 2 Jan 2006 15:04"), timeOfDayBucket(now))
	if !lastSpoke.IsZero() {
		fmt.Fprintf(&b, " · Last spoke: %s", formatRelativeGap(now, lastSpoke))
	} else {
		b.WriteString(" · First conversation")
	}
	if !sessStart.IsZero() && now.Sub(lastSpoke) <= sessionGapMax {
		mins := int(now.Sub(sessStart).Minutes())
		if mins >= 1 {
			fmt.Fprintf(&b, " · Session: %d min", mins)
		}
	}
	fmt.Fprintf(&b, "\nRecent tone: mood=%s, energy=%s, depth=%d/5 (follow the user's current energy first; snap straight to crisp normal tone for tasks, greetings, or topic shifts)\n\n", mood, energy, intensity)

	// 2. Tier 3 — Core Memory
	if len(facts) > 0 {
		b.WriteString("Core memory (durable facts & vibe):\n")
		for _, f := range facts {
			b.WriteString("- " + f + "\n")
		}
		b.WriteByte('\n')
	}

	// 3. Tier 2 — Recent Digest
	if digest.Text != "" {
		b.WriteString("Earlier context: " + digest.Text + "\n\n")
		// The next digest leaves it out.
		written, _ := m.known.Signal(digestKey)
		if gone := persona.Forgotten(m.known, written.At); len(gone) > 0 {
			b.WriteString("They asked you to forget this since. Never bring it up:\n- " + strings.Join(gone, "\n- ") + "\n\n")
		}
	}

	// 4. Tier 1 — Hot Window
	if len(turns) == 0 {
		b.WriteString("Recent conversation: none yet.\n\n")
	} else {
		b.WriteString("Recent conversation (oldest first):\n")
		for _, t := range turns {
			fmt.Fprintf(&b, "[%s] %s: %s\n", formatRelativeGap(now, t.At), t.Speaker, t.Text)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// FoldPrompt returns a compact prompt to asynchronously fold overflow turns
// into Tier 2 (Digest) and Tier 3 (Core Facts), or ("", false) when not enough
// turns have spilled over yet.
func (m *CompanionMemory) FoldPrompt() (string, bool) {
	pending, _ := m.turns()
	if len(pending) < foldBatchMin {
		return "", false
	}
	var digest talkDigest
	m.known.Get(digestKey, &digest)
	var b strings.Builder
	b.WriteString("You maintain compact companion memory for Axon Voice. Fold the overflow turns below into:\n")
	b.WriteString("1. \"digest\": 1-3 short sentences summarizing recent context (max 350 chars).\n")
	b.WriteString("2. \"facts\": ONLY durable new personal facts, preferences, inside jokes, or recurring setups (0 to 3 short bullets; omit transient chatter).\n")
	b.WriteString("Reply with JSON ONLY: {\"digest\":\"...\",\"facts\":[\"...\"]}\n\n")
	if digest.Text != "" {
		b.WriteString("Existing digest: " + digest.Text + "\n\n")
	}
	if facts := m.facts(); len(facts) > 0 {
		b.WriteString("Existing core facts:\n")
		for _, f := range facts {
			b.WriteString("- " + f + "\n")
		}
		b.WriteByte('\n')
	}
	gone := persona.Forgotten(m.known, time.Time{})
	if len(gone) > 0 {
		b.WriteString("The user asked to forget this. Leave it out of the digest and the facts, however it is worded:\n- " + strings.Join(gone, "\n- ") + "\n\n")
	}
	b.WriteString("Overflow turns to fold:\n")
	for _, t := range pending {
		fmt.Fprintf(&b, "%s %s: %s\n", t.At.Format("15:04"), t.Speaker, t.Text)
	}
	m.mu.Lock()
	m.foldTo = pending[len(pending)-1].At
	m.mu.Unlock()
	return b.String(), true
}

// ApplyFold keeps the digest and what is worth keeping longer. The turns of
// the last FoldPrompt are in it now.
func (m *CompanionMemory) ApplyFold(digest string, newFacts []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	digest = strings.TrimSpace(digest)
	if len(digest) > maxDigestLen {
		digest = strings.ToValidUTF8(digest[:maxDigestLen], "")
	}
	var d talkDigest
	m.known.Get(digestKey, &d)
	d.Text = cmp.Or(digest, d.Text)
	if m.foldTo.After(d.To) {
		d.To = m.foldTo.UTC().Round(0)
	}
	_ = m.known.Say(digestKey, d)
	gone := persona.Forgotten(m.known, time.Time{})
	for _, f := range newFacts {
		key := factKey + plain(f)
		_, had := m.known.Signal(key)
		forgotten := slices.ContainsFunc(gone, func(g string) bool { return plain(g) == plain(f) })
		if !had && !forgotten && key != factKey {
			_ = m.known.Say(key, strings.TrimSpace(f))
		}
	}
	m.tidy()
}

func timeOfDayBucket(t time.Time) string {
	h := t.Hour()
	switch {
	case h >= 5 && h < 12:
		return "morning"
	case h >= 12 && h < 17:
		return "afternoon"
	case h >= 17 && h < 22:
		return "evening"
	default:
		return "late night"
	}
}

func timeOfDayBaseline(t time.Time) (mood, energy string) {
	h := t.Hour()
	switch {
	case h >= 5 && h < 12:
		return "warm", "steady"
	case h >= 12 && h < 17:
		return "sharp", "high"
	case h >= 17 && h < 22:
		return "playful", "steady"
	default:
		return "chill", "low"
	}
}

func formatRelativeGap(now, then time.Time) string {
	d := now.Sub(then)
	switch {
	case d < 45*time.Second:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}
