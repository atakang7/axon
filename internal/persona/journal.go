package persona

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/letters"
)

// JournalEntry is one durable episodic memory archived to journal.jsonl whenever
// conversations fold or important milestones occur.
type JournalEntry struct {
	At      time.Time `json:"at"`
	Summary string    `json:"summary"`
	Facts   []string  `json:"facts,omitempty"`
	Tags    []string  `json:"tags,omitempty"`
}

// EpisodicJournal stores unbounded long-term episodic history on disk without
// bloating the live prompt, offering <2ms keyword + recency search via Recall.
type EpisodicJournal struct {
	mu      sync.Mutex
	path    string
	entries []JournalEntry
}

// LoadJournal opens dir/journal.jsonl and loads any existing entries.
func LoadJournal(dir string) *EpisodicJournal {
	j := &EpisodicJournal{}
	if dir == "" {
		return j
	}
	j.path = filepath.Join(dir, "journal.jsonl")
	f, err := os.Open(j.path)
	if err != nil {
		return j
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 512*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var e JournalEntry
		if json.Unmarshal([]byte(line), &e) == nil && (e.Summary != "" || len(e.Facts) > 0) {
			j.entries = append(j.entries, e)
		}
	}
	return j
}

// Append writes a new episodic entry to journal.jsonl.
func (j *EpisodicJournal) Append(entry JournalEntry) error {
	entry.Summary = strings.TrimSpace(entry.Summary)
	if entry.Summary == "" && len(entry.Facts) == 0 {
		return nil
	}
	if entry.At.IsZero() {
		entry.At = time.Now()
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.entries = append(j.entries, entry)
	if j.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(j.path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(j.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	b, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	return err
}

// Search ranks past journal episodes by query token overlap + recency.
// An empty query returns the most recent limit episodes.
func (j *EpisodicJournal) Search(query string, limit int) []JournalEntry {
	if limit <= 0 {
		limit = 5
	}
	j.mu.Lock()
	snap := append([]JournalEntry(nil), j.entries...)
	j.mu.Unlock()
	if len(snap) == 0 {
		return nil
	}

	terms := tokenizeQuery(query)
	if len(terms) == 0 {
		if len(snap) > limit {
			snap = snap[len(snap)-limit:]
		}
		// Return newest first.
		for l, r := 0, len(snap)-1; l < r; l, r = l+1, r-1 {
			snap[l], snap[r] = snap[r], snap[l]
		}
		return snap
	}

	type scored struct {
		entry JournalEntry
		score float64
	}
	var hits []scored
	n := len(snap)
	for i, e := range snap {
		blob := letters.Lower(e.Summary + " " + strings.Join(e.Facts, " ") + " " + strings.Join(e.Tags, " "))
		matches := 0
		for _, t := range terms {
			if strings.Contains(blob, t) {
				matches++
			}
		}
		if matches == 0 {
			continue
		}
		// Blend term hits with small recency tie-breaker.
		recency := float64(i) / float64(n+1)
		hits = append(hits, scored{entry: e, score: float64(matches) + 0.25*recency})
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].score > hits[j].score })
	if len(hits) > limit {
		hits = hits[:limit]
	}
	out := make([]JournalEntry, len(hits))
	for i, h := range hits {
		out[i] = h.entry
	}
	return out
}

func tokenizeQuery(q string) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		w := cur.String()
		cur.Reset()
		if len(w) >= 2 {
			out = append(out, w)
		}
	}
	for _, r := range letters.Lower(q) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r > 127 {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return out
}
