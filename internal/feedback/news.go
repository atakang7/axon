package feedback

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
)

// News is one finished piece of work, as the user should hear it.
type News struct {
	ID       int64     `json:"id"`
	Line     string    `json:"line"` // one or two plain sentences, ready to be spoken
	Question bool      `json:"question,omitempty"`
	Trouble  bool      `json:"trouble,omitempty"`
	Machine  string    `json:"machine,omitempty"`
	CardID   string    `json:"card_id,omitempty"`
	Project  string    `json:"project,omitempty"`
	URL      string    `json:"url,omitempty"`     // where the result can be seen
	Picture  string    `json:"picture,omitempty"` // a file on Machine
	At       time.Time `json:"at"`
	// Asked marks something the user asked to be told, such as a timer. It is
	// told even while news is muted, and to a plugin that starts later.
	Asked bool `json:"asked,omitempty"`
	// Answer marks what they wanted to know: the line itself is the result.
	Answer bool `json:"answer,omitempty"`

	card control.WorkCard
	told func()
	// still says whether it is to be told at all; nil is yes.
	still func() bool
	late  bool // from before a restart, it did not reach the user, or nobody was there or allowed to tell them
}

// keepNews is how much a listener that was away can catch up on, besides what
// the user has to hear.
const keepNews = 50

// must says whether the user still has to hear this, however much came after
// it: they asked for it, or somebody waits for their answer.
func (r *Router) must(n News) bool {
	switch {
	case r.held[n.ID] != nil: // it is being told
		return true
	case r.claimed[n.ID]:
		return false
	case n.Asked:
		return time.Since(n.At) < keepTold && (n.still == nil || n.still())
	}
	return (n.Question || n.Answer) && time.Since(n.At) < StillNews
}

// Tell turns a result into news for every listener.
func (r *Router) Tell(c control.WorkCard) News {
	n := News{
		Line: line(c), Question: c.Question != "", Trouble: c.Kind == control.CardError || c.VerifyStatus == "fail",
		Answer: c.Look, Machine: c.Machine, CardID: c.ID, Project: c.Project, URL: c.LiveURL, At: time.Now(), card: c,
	}
	for _, a := range c.Artifacts {
		if a.Type == "image" {
			n.Picture = a.Path
			break
		}
	}
	if r.Page != nil && n.URL != "" {
		n.URL = r.Page(c.Machine, n.URL)
	}
	if at := c.CreatedAt; !at.IsZero() && at.Before(r.born) { // from before a restart
		n.At, n.late = at, true
		if r.heard(n.key()) || (c.Status != "" && c.Status != control.CardOpen) {
			return News{}
		}
	}
	return r.publish(n)
}

// Remind tells the user something they asked to be told, due at the given
// time. told is called once a plugin has given it to them. still, if given, says
// whether they still want it by then. It is not a result: what "it" means stays
// as it was.
func (r *Router) Remind(line string, due time.Time, told func(), still func() bool) News {
	return r.publish(News{Line: line, At: due, Asked: true, told: told, still: still})
}

func (r *Router) publish(n News) News {
	r.mu.Lock()
	defer r.mu.Unlock()
	// Based on the clock, so a listener's place survives a restart.
	n.ID = max(r.lastID+1, time.Now().UnixMilli())
	r.lastID = n.ID
	n.late = n.late || len(r.subs) == 0
	r.news = append(r.news, n)
	if len(r.news) > keepNews {
		first, rest := -1, 0
		for i, n := range r.news {
			if !r.must(n) {
				if rest++; first < 0 {
					first = i
				}
			}
		}
		if rest > keepNews {
			delete(r.claimed, r.news[first].ID)
			r.news = slices.Delete(slices.Clone(r.news), first, first+1)
		}
	}
	for ch := range r.subs {
		select {
		case ch <- struct{}{}:
		default: // it has a wake-up waiting already
		}
	}
	return n
}

// Claim is called by a plugin right before it gives the user a piece of news.
// Only the first to ask gets true, so nothing is ever told twice. From then on
// "it" means that result.
func (r *Router) Claim(id int64) bool {
	ok := r.claim(id)
	if ok {
		r.Told(id, true)
	}
	return ok
}

// holdMost is how long another process may take to tell what it holds. Longer
// than that, it has ended.
const holdMost = 2 * time.Minute

// Hold is Claim by another process, for news that takes a while to give. It
// ends with Let.
func (r *Router) Hold(id int64) bool {
	if !r.claim(id) {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.held == nil {
		r.held = map[int64]*time.Timer{}
	}
	r.held[id] = time.AfterFunc(r.holdMost, func() { r.Let(id, false) })
	return true
}

// Let is Told for what was held.
func (r *Router) Let(id int64, reached bool) {
	r.mu.Lock()
	t := r.held[id]
	delete(r.held, id)
	r.mu.Unlock()
	if t != nil {
		t.Stop()
		r.Told(id, reached)
	}
}

// Told ends a claim that takes a while: whether the news reached the user. When
// it did not, it is news again, for whoever can reach them next.
func (r *Router) Told(id int64, reached bool) {
	r.mu.Lock()
	i := slices.IndexFunc(r.news, func(n News) bool { return n.ID == id })
	if i < 0 {
		r.mu.Unlock()
		return
	}
	n := r.news[i]
	if !reached {
		r.news = slices.Delete(slices.Clone(r.news), i, i+1)
		delete(r.claimed, id)
	}
	r.mu.Unlock()
	if reached {
		r.Tally.told(n.card)
		r.remember("Axon Voice", n.Line)
		if n.told != nil {
			n.told()
		}
		return
	}
	if k := n.key(); k != "" {
		_ = r.known.Forget(k, time.Now().Add(keepTold))
	}
	n.late = true
	r.publish(n)
}

func (r *Router) claim(id int64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.claimed[id] {
		return false
	}
	for _, n := range r.news {
		if n.ID == id {
			r.claimed[id] = true
			if n.still != nil && !n.still() {
				return false
			}
			if k := n.key(); k != "" {
				if r.heard(k) {
					return false
				}
				_ = r.known.SayUntil(k, gist(n.card), time.Now().Add(keepTold))
			}
			if !n.Asked {
				r.show(n.card)
			}
			return true
		}
	}
	return false
}

// Listeners is how many plugins are waiting for news right now.
func (r *Router) Listeners() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.subs)
}

// Latest is the ID of the newest news, where a new listener starts.
func (r *Router) Latest() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastID
}

// Listen calls each for all news after the given ID, in order, until ctx ends
// or each fails. What came while the user wanted quiet comes once they no
// longer do. A slow listener misses nothing that is still kept, and a new
// one also gets what the user asked to be told, or what was held up by a restart
// or came while nobody listened, and has not heard.
func (r *Router) Listen(ctx context.Context, after int64, each func(News) error) error {
	wake := make(chan struct{}, 1)
	r.mu.Lock()
	r.subs[wake] = struct{}{}
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.subs, wake)
		r.mu.Unlock()
	}()
	held := map[int64]bool{} // until the quiet ends
	for first := true; ; first = false {
		r.mu.Lock()
		var fresh []News
		for _, n := range r.news {
			if n.ID > after || (held[n.ID] || first && (n.Asked || n.late)) && !r.claimed[n.ID] {
				fresh = append(fresh, n)
			}
		}
		r.mu.Unlock()
		quiet := len(fresh) > 0 && r.Quiet != nil && r.Quiet()
		if !quiet && len(held) > 0 {
			fresh = r.stillNews(ctx, fresh, held)
			clear(held)
		}
		for _, n := range fresh {
			if quiet && !n.Asked {
				held[n.ID] = true
			} else if err := each(n); err != nil {
				return err
			}
			after = max(after, n.ID)
		}
		var look <-chan time.Time
		if len(held) > 0 {
			r.holdBack(held)
			look = time.After(quietEvery)
		}
		select {
		case <-look:
		case <-ctx.Done():
			return ctx.Err()
		case <-wake:
		}
	}
}

// quietEvery is how often a listener with news held back looks whether the user
// still wants quiet. They may have ended it on any of their machines.
const quietEvery = 2 * time.Second

// holdBack keeps news for whoever listens next, should this listener end first.
func (r *Router) holdBack(held map[int64]bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.news {
		if held[r.news[i].ID] {
			r.news[i].late = true
		}
	}
}

// stillNews leaves out what was held back until it was too old, or until the
// user had answered it.
func (r *Router) stillNews(ctx context.Context, all []News, held map[int64]bool) []News {
	answered := map[string]bool{}
	for _, c := range r.work.Cards(ctx) {
		answered[placeOf(c)] = c.Status != "" && c.Status != control.CardOpen
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.DeleteFunc(all, func(n News) bool {
		over := held[n.ID] && (time.Since(n.At) > StillNews || n.CardID != "" && answered[placeOf(n.card)])
		if over {
			r.claimed[n.ID] = true
		}
		return over
	})
}

// line says a result the way a person would: what it is about, what is true
// now, and what is asked. No IDs, no agents, no cards.
func line(c control.WorkCard) string {
	head := sentence(c.Headline)
	if c.Look && c.Summary != "" { // they asked, so they get the answer and not its title
		head = sentence(c.Summary)
	}
	if c.Project != "" && !strings.Contains(strings.ToLower(head), strings.ToLower(c.Project)) {
		head = c.Project + ": " + head
	}
	if c.VerifyStatus == "fail" && c.CycleID == "" {
		head += " Its checks are failing."
	}
	if c.VerifyStatus == "unverified" && c.CycleID == "" {
		if c.Checked == control.NothingChanged {
			head += " But no file changed."
		} else {
			head += " I couldn't check it."
		}
	}
	if q := strings.TrimSpace(c.Question); q != "" && !strings.Contains(head, q) {
		head += " " + q
	}
	return head
}

func sentence(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if s == "" || strings.ContainsAny(s[len(s)-1:], ".!?") || strings.HasSuffix(s, "…") {
		return s
	}
	return s + "."
}
