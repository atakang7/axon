package feedback

import (
	"sync"
	"time"
)

// Ring decides which news makes a phone sound. Results that come together are
// one interruption, however many messages they are.
type Ring struct {
	mu   sync.Mutex
	last time.Time
}

const together = 2 * time.Minute

// Sounds says whether this news makes a sound now. What needs the user, or
// what they asked to be told, always does.
func (r *Ring) Sounds(n News, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	needed := n.Question || n.Trouble || n.Asked || n.Answer
	if since := now.Sub(r.last); !needed && since >= 0 && since < together {
		return false
	}
	r.last = now
	return true
}

// Missed takes a sound back that did not reach the phone.
func (r *Ring) Missed() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.last = time.Time{}
}
