// Package feedback is the one place where finished work reaches the user and
// the user's words reach whoever made it.
//
// It has two halves. News is what the user should hear: one plain sentence per
// finished piece of work. Words is what they say back, wherever they say it:
// the Router works out which result is meant and passes the words on.
//
// Voice, the phone, the editor and the changed site are plugins on these two.
// None of them knows about agents or cards, and the Router knows none of them.
package feedback

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/stream"
)

// Work is what the Router needs from the agents' side.
type Work interface {
	// Cards are all results on every reachable machine, newest first.
	Cards(ctx context.Context) []control.WorkCard
	// Focused is the result open on a screen, and since when.
	Focused() (control.WorkCard, time.Time, bool)
	// Reply hands the words to the maker of a result. The error is an AwayError
	// when its machine cannot be reached.
	Reply(ctx context.Context, machine, cardID string, r control.CardReply) (control.WorkCard, error)
}

// Words is something the user said about a result. Only Text or Action is
// needed. The rest is what the plugin happens to know about where it was said.
type Words struct {
	Text    string `json:"text"`
	Action  string `json:"action,omitempty"` // "approve", "stop", "undo", "undo_anyway", "redo", "redo_anyway" or empty
	CardID  string `json:"card_id,omitempty"`
	Machine string `json:"machine,omitempty"`
	Project string `json:"project,omitempty"`
	URL     string `json:"url,omitempty"`   // the page it was said on
	File    string `json:"file,omitempty"`  // the file it was said on
	About   string `json:"about,omitempty"` // the part pointed at: an element, some lines
	// Heard is set when Axon itself passes on what the user told it, so it
	// remembers those words already.
	Heard bool `json:"heard,omitempty"`
	// Asked is the news they answer, word for word as the user was told it. It
	// has to have been a question.
	Asked string `json:"asked,omitempty"`
	// Key makes the same words said again count once, see control.NewKey.
	Key string `json:"key,omitempty"`
}

// Receipt says who got the words.
type Receipt struct {
	Card control.WorkCard `json:"card"`
	Line string           `json:"line"` // what to tell the user
	// Waiting means the machine is away and gets the words when it is back.
	Waiting bool `json:"waiting,omitempty"`
	// Tell means a nod would say too little: the user needs the line.
	Tell bool `json:"tell,omitempty"`
}

// UnclearError means the words could be about more than one result, or none.
// Its text is a question the user can answer.
type UnclearError struct{ Choices []string }

func (e *UnclearError) Error() string {
	switch len(e.Choices) {
	case 0:
		return "I don't know which work you mean. Which project is it?"
	case 1:
		return "Do you mean " + e.Choices[0] + "?"
	}
	last := len(e.Choices) - 1
	return "Which one do you mean: " + strings.Join(e.Choices[:last], ", ") + " or " + e.Choices[last] + "?"
}

// LostError means the words did not arrive. Its text is for the user; the cause
// is in Err.
type LostError struct {
	About string
	Err   error
}

func (e *LostError) Error() string {
	return "That didn't get through to " + e.About + ". Nothing was changed. Try once more, or say it as something new."
}
func (e *LostError) Unwrap() error { return e.Err }

var errNoWords = errors.New("nothing was said")

// Router connects the user's words to the work, and the work's news to the user.
type Router struct {
	// Page gives a result's page the address the user should open. Optional;
	// set it before use.
	Page func(machine, live string) string
	// Quiet is true while the user wants to hear only what they asked for. The
	// rest waits until they no longer do. It holds for every plugin. Optional;
	// set it before use.
	Quiet func() bool
	// Tally counts how often "done" was true. Optional; set it before use.
	Tally *Tally
	// Remember keeps what was said, wherever that was: on a page, in the editor,
	// by phone or aloud. Optional; set it before use.
	Remember func(speaker, text string)
	// Ask answers anything the user says that is not about one result.
	// Optional; set it before use.
	Ask func(ctx context.Context, text string) (string, error)
	// Got hears whether an answer of Ask reached the user where they asked. One
	// that did not is for it to pass on. Optional; set it before use.
	Got func(answer string, reached bool)
	// Held serves /v1/feedback/held, what the user said that nobody could
	// answer yet. Optional; set it before use.
	Held http.Handler

	work        Work
	born        time.Time
	known       *stream.Stream // which results the user heard of, on any machine
	waitingFile string         // see Keep

	mu       sync.Mutex
	news     []News
	claimed  map[int64]bool
	held     map[int64]*time.Timer // claimed by another process that is still telling it
	lastID   int64
	subs     map[chan struct{}]struct{}
	asks     map[string]*asking
	comeBack time.Duration // how long an answer waits for the page that asked
	holdMost time.Duration // see holdMost
	waits    []waiting     // said to machines that were away, oldest first; see passOn

	passing sync.Mutex // held while passing words on, so that none goes twice
}

func New(work Work) *Router {
	return &Router{work: work, known: stream.New(), comeBack: comeBack, holdMost: holdMost, born: time.Now(), claimed: map[int64]bool{}, subs: map[chan struct{}]struct{}{}}
}

// Say delivers the user's words to the maker of the result they are about.
func (r *Router) Say(ctx context.Context, w Words) (Receipt, error) {
	w.Text, w.Action = strings.TrimSpace(w.Text), strings.TrimSpace(w.Action)
	if w.Text == "" && w.Action == "" {
		return Receipt{}, errNoWords
	}
	if w.CardID == "" && w.Asked == "" && (w.Action == "" || strings.EqualFold(w.Action, "revise") || turns(w.Action)) {
		if action, n := severalWords(w.Text); action != "" {
			return r.several(ctx, w, action, n)
		}
	}
	card, err := r.Subject(ctx, w)
	if err != nil {
		return Receipt{}, err
	}
	if w.Action == "" || strings.EqualFold(w.Action, "revise") {
		if a := undoWords(w.Text, r.willBeUndone(card)); a != "" {
			w.Action = a
		}
	}
	text := w.Text
	if about := strings.TrimSpace(w.About); about != "" && text != "" {
		text += "\n\nThe user was pointing at this: " + about
	}
	wrong := saidDone(card) && w.Action != "approve" && soundsBroken(w.Text)
	if wrong && (w.Action == "" || strings.EqualFold(w.Action, "revise")) {
		text += proveIt
	}
	// Queued, so a second remark never throws away the first.
	reply := control.CardReply{Text: text, Action: w.Action, Mode: control.ModeQueue, Wrong: wrong, Key: w.Key}
	if reply.Key == "" {
		reply.Key = control.NewKey()
	}
	if _, behind := r.nextFor(card.Machine); behind && card.Machine != "" {
		r.passOn(ctx, card.Machine) // what was said before comes first
	}
	willBe, kept := r.willBeUndone(card), false
	if turns(w.Action) || willBe && (w.Action == "" || strings.EqualFold(w.Action, "revise")) {
		kept = r.neverMind(card) && willBe != strings.HasPrefix(strings.ToLower(w.Action), "undo")
		if kept && turns(w.Action) && willBe != card.Undone { // it was never done, so there is nothing to turn
			line := "All right, I'll leave it as it is."
			if !w.Heard {
				r.remember("User", fmt.Sprintf("About %q: %s", card.Headline, cmp.Or(w.Text, w.Action)))
				r.remember("Axon Voice", line)
			}
			r.show(card)
			return Receipt{Card: card, Line: line, Tell: true}, nil
		}
	}
	got, err := r.work.Reply(ctx, card.Machine, card.ID, reply)
	var busy *control.BusyError
	free := false // it is done once the agent is free
	if errors.As(err, &busy) && canWait(w.Action) && r.waitWith(card, reply, true) == nil {
		got, err, free = card, nil, true
	}
	var away *AwayError
	later := false
	if errors.As(err, &away) {
		if !canWait(w.Action) {
			r.show(card)
			return Receipt{}, away
		}
		if r.waitWith(card, reply, false) == nil {
			got, err, later = card, nil, true
		}
	}
	var no *control.UndoError
	if errors.As(err, &no) {
		r.show(card) // "anyway" is about this one
		return Receipt{}, no
	}
	if err != nil {
		return Receipt{}, &LostError{About: nameOf(card), Err: err}
	}
	if wrong {
		r.Tally.wrong(card, w.Text)
	}
	if got.Machine == "" {
		got.Machine = card.Machine
	}
	r.show(got)
	line := "On it."
	if got.AgentID == "" {
		line = "Noted." // a script made it: nobody is working on it now
	} else if wrong {
		line = "I told you that was done, and it wasn't. On it."
	}
	switch strings.ToLower(w.Action) {
	case "approve":
		line = "Good."
	case "stop":
		line = "Stopped."
	default:
		if !later && !free && turns(w.Action) {
			line = r.turnedLine(w.Action, got)
		}
	}
	if free {
		line = "The agent there is in the middle of something else. I'll undo it as soon as that's done."
		if strings.HasPrefix(strings.ToLower(w.Action), "redo") {
			line = strings.Replace(line, "undo it", "bring it back", 1)
		}
	}
	if kept && willBe && !later {
		line += " Then I won't undo it."
	}
	if later {
		line = "I can't reach " + card.Machine + " right now. I'll pass it on when it's back."
	}
	if !w.Heard {
		said := w.Text
		if said == "" {
			said = w.Action
		}
		if w.About != "" {
			said += " (pointing at " + w.About + ")"
		}
		r.remember("User", fmt.Sprintf("About %q: %s", card.Headline, said))
		r.remember("Axon Voice", line)
	}
	return Receipt{Card: got, Line: line, Waiting: later || free, Tell: later || turns(w.Action)}, nil
}

func (r *Router) remember(speaker, text string) {
	if r.Remember != nil {
		r.Remember(speaker, text)
	}
}

// turnedLine is what to say once a result was taken back or brought back.
func (r *Router) turnedLine(action string, got control.WorkCard) string {
	if strings.HasPrefix(strings.ToLower(action), "undo") {
		r.Tally.change(func(s *Trust) { s.Undone++ })
		but := ""
		if got.UndoneBut != "" {
			but = " I couldn't look into " + got.UndoneBut + ", so I left that as it is now."
		}
		if n := got.UndoneFiles; n != 1 {
			return fmt.Sprintf("Undone. %d files are as they were before.%s", n, but)
		}
		return "Undone. One file is as it was before." + but
	}
	if got.Undone { // an older Axon there has the agent do it
		return "On it."
	}
	r.Tally.change(func(s *Trust) { s.Undone = max(s.Undone-1, 0) })
	return "It's back, just as it was."
}

// turns is whether the action takes a result back or brings it back.
func turns(action string) bool {
	switch strings.ToLower(action) {
	case "undo", "undo_anyway", "redo", "redo_anyway":
		return true
	}
	return false
}

// undoWords recognises the plain wish to take a result back, or to have one
// again that is undone. Anything with more in it ("undo the blue part") is for
// the agent.
func undoWords(s string, undone bool) string {
	s = plain(s)
	if undone {
		bare := strings.TrimPrefix(strings.TrimSuffix(s, " anyway"), "yine de ")
		switch bare {
		case "bring it back", "bring that back", "bring this back", "put it back", "put that back", "redo", "redo it", "redo that",
			"undo the undo", "undo the undoing", "restore it", "geri getir", "onu geri getir", "bunu geri getir", "geri koy":
			if bare != s {
				return "redo_anyway"
			}
			return "redo"
		}
	}
	switch s {
	case "undo", "undo that", "undo it", "undo this", "take that back", "take it back", "put it back",
		"revert", "revert that", "revert it", "revert this", "roll it back", "roll that back", "undo the change", "undo that change",
		"undo your change", "undo the changes", "undo your changes", "undo the last change", "undo your last change", "undo what you did",
		"geri al", "bunu geri al", "onu geri al", "geri alir", "bunu geri alir", "onu geri alir":
		return "undo"
	case "undo anyway", "undo it anyway", "undo that anyway", "yine de geri al":
		return "undo_anyway"
	}
	return ""
}

// Subject is the result the words are about. What the plugin knows for sure
// comes first, then what the user has in front of them, then what they heard
// last. It never guesses between two.
func (r *Router) Subject(ctx context.Context, w Words) (control.WorkCard, error) {
	if w.Asked != "" {
		if c, ok := r.asked(w.Asked); ok {
			return c, nil
		}
		return control.WorkCard{}, &UnclearError{}
	}
	placed := w.CardID != "" || w.URL != "" || w.File != "" || w.Project != ""
	if !placed {
		if c, ok := r.inFront(); ok {
			return c, nil
		}
	}
	cards := r.work.Cards(ctx)
	if placed {
		var hits []control.WorkCard
		for _, c := range cards {
			if about(c, w) {
				hits = append(hits, c)
			}
		}
		if len(hits) == 0 { // its machine may be away: what the user was told is still known
			hits = r.heardOf(w)
		}
		if len(hits) == 0 {
			return control.WorkCard{}, &UnclearError{}
		}
		best := hits[0] // newest first
		if w.File != "" {
			for _, c := range hits { // the innermost folder made it
				if len(c.Cwd) > len(best.Cwd) {
					best = c
				}
			}
		}
		return best, nil
	}

	// Nothing was shown yet: only a single open result is unmistakable.
	var open []control.WorkCard
	names := []string{}
	seen := map[string]bool{}
	for _, c := range cards {
		if c.Status != control.CardOpen {
			continue
		}
		open = append(open, c)
		if n := nameOf(c); !seen[n] && len(names) < 3 {
			seen[n] = true
			names = append(names, n)
		}
	}
	if len(open) > 0 && len(names) == 1 {
		return open[0], nil
	}
	return control.WorkCard{}, &UnclearError{Choices: names}
}

// inFront is the result the user opened or heard last, whichever is newer.
func (r *Router) inFront() (control.WorkCard, bool) {
	shown, at := r.it()
	focused, since, ok := r.work.Focused()
	if ok && (shown.ID == "" || since.After(at)) {
		return focused, true
	}
	return shown, shown.ID != ""
}

// asked is the result the user was asked about with that line.
func (r *Router) asked(line string) (control.WorkCard, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := len(r.news) - 1; i >= 0; i-- {
		if n := r.news[i]; n.Line == line {
			return n.card, n.Question && r.claimed[n.ID]
		}
	}
	return control.WorkCard{}, false
}

// heardOf are the results the user was told about that the words fit, newest
// first.
func (r *Router) heardOf(w Words) []control.WorkCard {
	r.mu.Lock()
	defer r.mu.Unlock()
	var hits []control.WorkCard
	if it, _ := r.it(); it.ID != "" && about(it, w) {
		hits = append(hits, it)
	}
	for i := len(r.news) - 1; i >= 0; i-- {
		if c := r.news[i].card; c.ID != "" && about(c, w) {
			hits = append(hits, c)
		}
	}
	var before []control.WorkCard // what was told before a restart, or by another machine
	for _, c := range r.told() {
		if c.ID != "" && about(c, w) {
			before = append(before, c)
		}
	}
	slices.SortFunc(before, func(a, b control.WorkCard) int { return b.CreatedAt.Compare(a.CreatedAt) })
	return append(hits, before...)
}

// itKey remembers the last result the user heard, saw or answered: what "it"
// means, on whichever of their machines they say it, and after a restart.
const itKey = "it"

func (r *Router) show(c control.WorkCard) {
	c.Artifacts = nil
	_ = r.known.SayUntil(itKey, c, time.Now().Add(keepTold))
}

func (r *Router) it() (c control.WorkCard, at time.Time) {
	if s, ok := r.known.Signal(itKey); ok && s.Read(&c) == nil {
		at = s.At
	}
	return c, at
}

func about(c control.WorkCard, w Words) bool {
	if w.CardID != "" && c.ID != w.CardID {
		return false
	}
	if w.Machine != "" && !strings.EqualFold(c.Machine, w.Machine) {
		return false
	}
	if w.Project != "" && !control.About(w.Project, c.Project, c.Cwd) {
		return false
	}
	if w.URL != "" && !samePage(c.LiveURL, w.URL) {
		return false
	}
	return w.File == "" || inside(c.Cwd, w.File)
}

// samePage compares what serves two addresses; the path is whatever part of
// the site the user is on.
func samePage(a, b string) bool {
	ua, errA := url.Parse(a)
	ub, errB := url.Parse(b)
	if errA != nil || errB != nil || ua.Host == "" || ub.Host == "" || ua.Port() != ub.Port() {
		return false
	}
	return strings.EqualFold(ua.Hostname(), ub.Hostname()) || (loopback(ua.Hostname()) && loopback(ub.Hostname()))
}

func loopback(host string) bool {
	ip := net.ParseIP(host)
	return strings.EqualFold(host, "localhost") || (ip != nil && (ip.IsLoopback() || ip.IsUnspecified()))
}

func inside(dir, file string) bool {
	if dir == "" {
		return false
	}
	if runtime.GOOS == "windows" {
		dir, file = strings.ToLower(dir), strings.ToLower(file)
	}
	rel, err := filepath.Rel(dir, file)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// nameOf is what the user would call the work.
func nameOf(c control.WorkCard) string {
	if c.Project != "" {
		return c.Project
	}
	return c.Headline
}
