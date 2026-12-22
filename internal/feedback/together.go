package feedback

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
	"time"
)

// keepTold is how many told results are remembered: as many as can come up
// again when a machine is back.
const keepTold = 500

// key names a piece of news the same way on every machine. What it says belongs
// to it: a result can change and be news again. Reminders have none, because
// who rings them is settled elsewhere.
func (n News) key() string {
	id := n.CardID
	if id == "" {
		id = n.card.AgentID
	}
	if n.Asked || id == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(n.Line))
	key := strings.ToLower(n.Machine) + "/" + id + "/" + hex.EncodeToString(sum[:6])
	if n.CardID == "" { // the same trouble tomorrow is news
		key += n.At.UTC().Format("/2006-01-02")
	}
	return key
}

func (r *Router) forgetLocked() {
	if len(r.told) <= keepTold {
		return
	}
	keys := make([]string, 0, len(r.told))
	for k := range r.told {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return r.told[keys[i]].Before(r.told[keys[j]]) })
	for _, k := range keys[:len(keys)-keepTold] {
		delete(r.told, k)
	}
}

// Take is what the user was told here, for their other machines.
func (r *Router) Take() (json.RawMessage, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return json.Marshal(r.told)
}

// Merge takes in what the user was told elsewhere: it is not told again.
func (r *Router) Merge(_ string, theirs json.RawMessage) error {
	var told map[string]time.Time
	if err := json.Unmarshal(theirs, &told); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.told == nil {
		r.told = map[string]time.Time{}
	}
	for k, at := range told {
		if have, ok := r.told[k]; !ok || at.Before(have) {
			r.told[k] = at
		}
	}
	r.forgetLocked()
	return nil
}
