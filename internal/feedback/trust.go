package feedback

import (
	"encoding/json"
	"os"
	"regexp"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/letters"
)

// Trust counts how often "done" was true. A result the user was told is done,
// and then finds broken, is a false "done": the target is none.
type Trust struct {
	Since  time.Time `json:"since"`
	Done   int       `json:"done"`   // results told as done and checked
	Wrong  int       `json:"wrong"`  // of those, how many the user found broken
	Undone int       `json:"undone"` // how many they took back, for whatever reason
	Latest []Wrong   `json:"latest,omitempty"`
}

// Wrong is one false "done": what was said, and what the user found.
type Wrong struct {
	Said  string    `json:"said"`
	Found string    `json:"found"`
	At    time.Time `json:"at"`

	Card string `json:"card,omitempty"`
}

// Tally keeps Trust in a file.
type Tally struct {
	File string

	mu sync.Mutex
}

const keepWrong = 20

func (t *Tally) Read() Trust {
	if t == nil {
		return Trust{}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.readLocked()
}

func (t *Tally) readLocked() (s Trust) {
	if b, err := os.ReadFile(t.File); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	return s
}

func (t *Tally) change(f func(*Trust)) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.readLocked()
	if s.Since.IsZero() {
		s.Since = time.Now()
	}
	f(&s)
	if b, err := json.MarshalIndent(s, "", "  "); err == nil {
		_ = atomicfile.Save(t.File, b)
	}
}

// told counts a result the user has just heard of.
func (t *Tally) told(c control.WorkCard) {
	if saidDone(c) {
		t.change(func(s *Trust) { s.Done++ })
	}
}

// wrong notes a false "done", once for each time it was said.
func (t *Tally) wrong(c control.WorkCard, words string) {
	key := c.ID + " " + c.Headline
	t.change(func(s *Trust) {
		for _, w := range s.Latest {
			if w.Card == key {
				return
			}
		}
		s.Wrong++
		s.Latest = append([]Wrong{{Said: line(c), Found: words, At: time.Now(), Card: key}}, s.Latest...)
		if len(s.Latest) > keepWrong {
			s.Latest = s.Latest[:keepWrong]
		}
	})
}

func saidDone(c control.WorkCard) bool { return c.VerifyStatus == "pass" }

// The words are compared in the letters of letters.Lower: every i has its dot.
var brokenRe = regexp.MustCompile(`(?i)\b(?:(?:doesn|didn|isn|don|won|can|couldn)['’]?t (?:even )?(?:work|open|load|start|run|show|change|respond|play|click|scroll|fixed)|does not (?:work|open|load|start|run|show)|is not (?:working|fixed|there)|not working|(?:is|are|it['’]?s|still|completely) broken|still (?:wrong|the same|not|fails?|failing|crash(?:es|ing)?|there)|crash(?:es|ed|ing)|nothing (?:changed|happens|happened)|(?:gives|get|getting|shows|throws) an? (?:\w+ )?error)\b|çalişmiyor|açilmiyor|bozuk|bozulmuş|olmamiş|düzelmemiş|değişmemiş|hâlâ ayni|hala ayni|hata veriyor`)

// soundsBroken reports words that say a result does not do what was said, and
// not merely that the user would like it different.
func soundsBroken(words string) bool { return brokenRe.MatchString(letters.Lower(words)) }

// proveIt goes with such words to whoever made it: what the checks missed once
// must not get past them again.
const proveIt = "\n\n[From Axon: this was told as done and its checks passed, and the user finds it broken. First see for yourself what they see. Then add a check that fails because of it, and fix it so that the check passes.]"
