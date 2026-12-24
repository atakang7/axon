package feedback

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/stream"
)

// keepTold is how long a told result is remembered: as long as it can come up
// again when a machine is back.
const keepTold = 30 * 24 * time.Hour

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
	key := toldOf(n.Machine) + id + "/" + hex.EncodeToString(sum[:6])
	if n.CardID == "" { // the same trouble tomorrow is news
		key += n.At.UTC().Format("/2006-01-02")
	}
	return key
}

// toldOf begins the keys of what the user was told of a machine's results.
func toldOf(machine string) string { return "told/" + strings.ToLower(machine) + "/" }

// Keep holds what the user was told in known, where their other machines learn
// of it too, and words that wait for another machine in a file. So a restart
// neither repeats nor loses anything. Call it before use.
func (r *Router) Keep(known *stream.Stream, waiting string) {
	r.known, r.waitingFile = known, waiting
	r.loadWaiting()
}

func (r *Router) heard(key string) bool {
	_, ok := r.known.Signal(key)
	return ok
}

// gist is what has to be known of a result to answer it later, when the machine
// that has it may be off.
func gist(c control.WorkCard) control.WorkCard {
	return control.WorkCard{ID: c.ID, AgentID: c.AgentID, Machine: c.Machine, Project: c.Project, Cwd: c.Cwd, Kind: c.Kind, Headline: c.Headline,
		LiveURL: c.LiveURL, Before: c.Before, After: c.After, Undone: c.Undone, Look: c.Look, CreatedAt: c.CreatedAt}
}

// told are the results the user was told of, on any of their machines, by
// place. An older Axon left only the place.
func (r *Router) told() map[string]control.WorkCard {
	all := map[string]control.WorkCard{}
	for _, s := range r.known.All("told/") {
		var c control.WorkCard
		_ = s.Read(&c)
		all[s.Key[:strings.LastIndex(s.Key, "/")]] = c
	}
	return all
}

func placeOf(c control.WorkCard) string { return toldOf(c.Machine) + c.ID }

// StillNews is how old a result can be and still be told: from Friday evening
// to Monday morning.
const StillNews = 3 * 24 * time.Hour

// since is from when a machine's results are news to a router that has just
// started. Zero means from now on: the user never heard from that machine.
func (r *Router) since(machine string) time.Time {
	if len(r.known.All(toldOf(machine))) > 0 {
		return r.born.Add(-StillNews)
	}
	return time.Time{}
}
