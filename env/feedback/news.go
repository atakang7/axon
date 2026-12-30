package feedback

import (
	"context"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/env/control"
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

	card control.WorkCard
}

// keepNews is how much a listener that was away can catch up on.
const keepNews = 50

// Tell turns a result into news for every listener.
func (r *Router) Tell(c control.WorkCard) News {
	n := News{
		Line: line(c), Question: c.Question != "", Trouble: c.Kind == control.CardError || c.VerifyStatus == "fail",
		Machine: c.Machine, CardID: c.ID, Project: c.Project, URL: c.LiveURL, At: time.Now(), card: c,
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
	r.mu.Lock()
	defer r.mu.Unlock()
	// Based on the clock, so a listener's place survives a restart.
	n.ID = max(r.lastID+1, n.At.UnixMilli())
	r.lastID = n.ID
	r.news = append(r.news, n)
	if len(r.news) > keepNews {
		delete(r.claimed, r.news[0].ID)
		r.news = append([]News(nil), r.news[1:]...)
	}
	for ch := range r.subs {
		select {
		case ch <- struct{}{}:
		default: // it has a wake-up waiting already
		}
	}
	return n
}

// Announce turns a plain spoken notice (such as a finished timer) into news
// for every listener without changing which work result "it" refers to.
func (r *Router) Announce(machine, text string) News {
	text = sentence(text)
	if text == "" {
		return News{}
	}
	n := News{
		Line:    text,
		Machine: machine,
		At:      time.Now(),
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	n.ID = max(r.lastID+1, n.At.UnixMilli())
	r.lastID = n.ID
	r.news = append(r.news, n)
	if len(r.news) > keepNews {
		delete(r.claimed, r.news[0].ID)
		r.news = append([]News(nil), r.news[1:]...)
	}
	for ch := range r.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	return n
}

// Claim is called by a plugin right before it gives the user a piece of news.
// Only the first to ask gets true, so nothing is ever told twice. When the
// news is about a work card, "it" means that result from then on.
func (r *Router) Claim(id int64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.claimed[id] {
		return false
	}
	for _, n := range r.news {
		if n.ID == id {
			r.claimed[id] = true
			if n.CardID != "" {
				r.shown, r.shownAt = n.card, time.Now()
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
// or each fails. A slow listener misses nothing that is still kept.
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
	for {
		r.mu.Lock()
		var fresh []News
		for _, n := range r.news {
			if n.ID > after {
				fresh = append(fresh, n)
			}
		}
		r.mu.Unlock()
		for _, n := range fresh {
			if err := each(n); err != nil {
				return err
			}
			after = n.ID
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wake:
		}
	}
}

// line says a result the way a person would: what it is about, what is true
// now, and what is asked. No IDs, no agents, no cards.
func line(c control.WorkCard) string {
	head := sentence(c.Headline)
	if c.Project != "" && !strings.Contains(strings.ToLower(head), strings.ToLower(c.Project)) {
		head = c.Project + ": " + head
	}
	if c.VerifyStatus == "fail" && c.CycleID == "" {
		head += " Its checks are failing."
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
