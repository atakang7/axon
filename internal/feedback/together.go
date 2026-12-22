package feedback

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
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

// Keep holds what the user was told in a file, so that a restart neither
// repeats it nor loses what they have not heard. Call it before use.
func (r *Router) Keep(file string) {
	r.file = file
	if b, err := os.ReadFile(file); err == nil {
		_ = json.Unmarshal(b, &r.told)
	}
	r.loadWaiting()
}

// stillNews is how old a result can be and still be told after a restart.
const stillNews = 6 * time.Hour

// since is from when a machine's results are news to a router that has just
// started. Zero means from now on: the user never heard from that machine.
func (r *Router) since(machine string) time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	for k := range r.told {
		if strings.HasPrefix(k, strings.ToLower(machine)+"/") {
			return r.born.Add(-stillNews)
		}
	}
	return time.Time{}
}

func (r *Router) toldChangedLocked() {
	r.forgetLocked()
	if r.file != "" {
		if b, err := json.Marshal(r.told); err == nil {
			_ = atomicfile.Save(r.file, b)
		}
	}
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
	changed := false
	for k, at := range told {
		if have, ok := r.told[k]; !ok || at.Before(have) {
			r.told[k], changed = at, true
		}
	}
	if changed {
		r.toldChangedLocked()
	}
	return nil
}
