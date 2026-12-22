package voice

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
	"github.com/atakang7/axon/v2/internal/roster"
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

// CompanionMemory is the 3-tier, non-bloating memory + time + organic mood
// primitive for `axon voice`. All state persists atomically to Dir/memory.json.
type CompanionMemory struct {
	mu   sync.Mutex
	path string
	seen os.FileInfo // the file as last read or written here
	// foldTo is the newest turn in the last FoldPrompt: later ones are not in
	// its digest yet.
	foldTo time.Time

	memoryState
}

type memoryState struct {
	Turns        []TurnEntry `json:"turns,omitempty"`        // Tier 1: Hot Window (cap 10)
	Digest       string      `json:"digest,omitempty"`       // Tier 2: Rolling Recent Digest (<= 3 sentences)
	Facts        []string    `json:"facts,omitempty"`        // Tier 3: Core Memory (cap 25 bullets)
	PendingFold  []TurnEntry `json:"pending_fold,omitempty"` // overflow waiting for async fold
	Mood         string      `json:"mood,omitempty"`         // warm, playful, sharp, dry, flirty, chill, hyped, tired
	Energy       string      `json:"energy,omitempty"`       // low, steady, high
	Intensity    int         `json:"intensity,omitempty"`    // 1 (light) .. 5 (deeply immersed)
	MoodAt       time.Time   `json:"mood_at,omitempty"`
	SessionStart time.Time   `json:"session_start,omitempty"`
	LastSpoke    time.Time   `json:"last_spoke,omitempty"`
	FoldedTo     time.Time   `json:"folded_to,omitempty"` // turns up to here are in Digest
}

// LoadCompanionMemory loads Dir/memory.json, or returns an initialized empty
// memory if none exists yet.
func LoadCompanionMemory(dir string) *CompanionMemory {
	m := &CompanionMemory{}
	if dir != "" {
		m.path = filepath.Join(dir, "memory.json")
		m.freshLocked()
	}
	return m
}

// freshLocked takes over what another process remembered: the voice and the
// phone are one conversation, held by two programs.
func (m *CompanionMemory) freshLocked() {
	if m.path == "" {
		return
	}
	st, err := os.Stat(m.path)
	if err != nil || (m.seen != nil && st.ModTime().Equal(m.seen.ModTime()) && st.Size() == m.seen.Size()) {
		return
	}
	data, err := atomicfile.Read(m.path)
	if err != nil {
		return
	}
	var s memoryState
	if json.Unmarshal(data, &s) == nil {
		m.memoryState, m.seen = s, st
	}
}

func (m *CompanionMemory) saveLocked() {
	if m.path == "" {
		return
	}
	if data, err := json.MarshalIndent(m.memoryState, "", "  "); err == nil {
		if roster.WriteAtomic(m.path, data) == nil {
			m.seen, _ = os.Stat(m.path)
		}
	}
}

// Record appends one turn to Tier 1, updates session/last-spoke clocks, and
// spills overflow turns into PendingFold for asynchronous background folding.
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
	m.freshLocked()

	if m.LastSpoke.IsZero() || now.Sub(m.LastSpoke) > sessionGapMax {
		m.SessionStart = now
	}
	m.LastSpoke = now
	m.Turns = append(m.Turns, TurnEntry{At: now, Speaker: speaker, Text: text})
	m.spill()
	m.saveLocked()
}

// spill moves what is past the hot window into PendingFold, which is bounded
// too: offline runs must not grow it forever.
func (s *memoryState) spill() {
	if over := len(s.Turns) - hotWindowCap; over > 0 {
		s.PendingFold = append(s.PendingFold, s.Turns[:over]...)
		s.Turns = append([]TurnEntry(nil), s.Turns[over:]...)
	}
	if over := len(s.PendingFold) - 30; over > 0 {
		s.PendingFold = append([]TurnEntry(nil), s.PendingFold[over:]...)
	}
}

// UpdateMood records an organic mood/energy/intensity shift from the assistant's reply.
func (m *CompanionMemory) UpdateMood(now time.Time, mood, energy string, intensity int) {
	mood = strings.ToLower(strings.TrimSpace(mood))
	energy = strings.ToLower(strings.TrimSpace(energy))
	if mood == "" && energy == "" && intensity <= 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.freshLocked()
	if mood != "" {
		if mood == m.Mood && intensity <= 0 && m.Intensity < 5 {
			m.Intensity++
		}
		m.Mood = mood
	}
	if energy != "" {
		m.Energy = energy
	}
	if intensity > 0 {
		if intensity > 5 {
			intensity = 5
		}
		m.Intensity = intensity
	}
	if m.Intensity <= 0 {
		m.Intensity = 1
	}
	m.MoodAt = now
	m.saveLocked()
}

// EffectiveMood returns the current mood, energy, and intensity, gently decaying
// back to a natural time-of-day baseline after idle hours.
func (m *CompanionMemory) EffectiveMood(now time.Time) (mood, energy string, intensity int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.freshLocked()
	baseMood, baseEnergy := timeOfDayBaseline(now)
	if m.Mood == "" || m.MoodAt.IsZero() || now.Sub(m.MoodAt) > moodDecayMax {
		return baseMood, baseEnergy, 1
	}
	mood = m.Mood
	energy = m.Energy
	if energy == "" {
		energy = baseEnergy
	}
	intensity = m.Intensity
	if intensity <= 0 {
		intensity = 1
	}
	return mood, energy, intensity
}

// RecentTurns returns a copy of the Tier 1 hot window turns for multi-turn
// message construction.
func (m *CompanionMemory) RecentTurns() []TurnEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.freshLocked()
	return append([]TurnEntry(nil), m.Turns...)
}

// FormatContext renders Time, Organic Mood, Core Memory, Recent Digest, and
// Hot Window into a compact ~250-350 token prompt block.
func (m *CompanionMemory) FormatContext(now time.Time) string {
	mood, energy, intensity := m.EffectiveMood(now)

	m.mu.Lock()
	lastSpoke := m.LastSpoke
	sessStart := m.SessionStart
	facts := append([]string(nil), m.Facts...)
	digest := m.Digest
	// What waits to be folded is in no digest yet: without it, Axon would not
	// know what was said a dozen turns ago.
	turns := append(append([]TurnEntry(nil), m.PendingFold...), m.Turns...)
	m.mu.Unlock()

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
	fmt.Fprintf(&b, "\nEmotional wave right now: mood=%s, energy=%s, depth=%d/5 (linger in it and let it build naturally; don't rush out)\n\n", mood, energy, intensity)

	// 2. Tier 3 — Core Memory
	if len(facts) > 0 {
		b.WriteString("Core memory (durable facts & vibe):\n")
		for _, f := range facts {
			b.WriteString("- " + f + "\n")
		}
		b.WriteByte('\n')
	}

	// 3. Tier 2 — Recent Digest
	if digest != "" {
		b.WriteString("Earlier context: " + digest + "\n\n")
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
	m.mu.Lock()
	defer m.mu.Unlock()
	m.freshLocked()
	if len(m.PendingFold) < foldBatchMin {
		return "", false
	}
	var b strings.Builder
	b.WriteString("You maintain compact companion memory for Axon Voice. Fold the overflow turns below into:\n")
	b.WriteString("1. \"digest\": 1-3 short sentences summarizing recent context (max 350 chars).\n")
	b.WriteString("2. \"facts\": ONLY durable new personal facts, preferences, inside jokes, or recurring setups (0 to 3 short bullets; omit transient chatter).\n")
	b.WriteString("Reply with JSON ONLY: {\"digest\":\"...\",\"facts\":[\"...\"]}\n\n")
	if m.Digest != "" {
		b.WriteString("Existing digest: " + m.Digest + "\n\n")
	}
	if len(m.Facts) > 0 {
		b.WriteString("Existing core facts:\n")
		for _, f := range m.Facts {
			b.WriteString("- " + f + "\n")
		}
		b.WriteByte('\n')
	}
	b.WriteString("Overflow turns to fold:\n")
	for _, t := range m.PendingFold {
		fmt.Fprintf(&b, "%s %s: %s\n", t.At.Format("15:04"), t.Speaker, t.Text)
	}
	m.foldTo = m.PendingFold[len(m.PendingFold)-1].At
	return b.String(), true
}

// ApplyFold commits the folded digest and deduplicated core facts, clearing
// PendingFold and enforcing hard size caps.
func (m *CompanionMemory) ApplyFold(digest string, newFacts []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.freshLocked()
	digest = strings.TrimSpace(digest)
	if len(digest) > maxDigestLen {
		digest = strings.ToValidUTF8(digest[:maxDigestLen], "")
	}
	if digest != "" {
		m.Digest = digest
	}
	seen := map[string]bool{}
	for _, f := range m.Facts {
		seen[strings.ToLower(strings.TrimSpace(f))] = true
	}
	for _, f := range newFacts {
		clean := strings.TrimSpace(f)
		key := strings.ToLower(clean)
		if clean == "" || seen[key] {
			continue
		}
		seen[key] = true
		m.Facts = append(m.Facts, clean)
	}
	if len(m.Facts) > coreFactsCap {
		m.Facts = m.Facts[len(m.Facts)-coreFactsCap:]
	}
	var later []TurnEntry
	for _, t := range m.PendingFold {
		if t.At.After(m.foldTo) {
			later = append(later, t)
		}
	}
	m.PendingFold = later
	if m.foldTo.After(m.FoldedTo) {
		m.FoldedTo = m.foldTo
	}
	m.saveLocked()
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
