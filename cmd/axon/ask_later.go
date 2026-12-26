package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
	"github.com/atakang7/axon/v2/internal/netx"
	"github.com/atakang7/axon/v2/internal/phone"
)

// patient answers the user, and holds on to what they said until it is answered,
// so they never have to say it twice: not when the model cannot be reached, and
// not when Axon ends while it thinks.
type patient struct {
	// think answers. An error means nothing was done.
	think func(ctx context.Context, text string) (string, error)
	hear  func(ctx context.Context, ogg []byte) (string, error)
	// tell gives the user an answer that came late, wherever they are.
	tell func(line string, told func())
	file string

	one  chan struct{} // one conversation, however many places it comes from
	wake chan struct{}
	gone chan struct{}   // closed when run has ended
	end  context.Context // of the daemon

	mu       sync.Mutex
	kept     heldWords
	thinking int // how many of the held words are being answered
}

type heldWords struct {
	Said   []heldWord `json:"said,omitempty"`
	Answer []string   `json:"answers,omitempty"` // found, and not told yet
	From   []string   `json:"from,omitempty"`    // what was handed over last, by name
}

type heldWord struct {
	Text string    `json:"text,omitempty"`
	Note []byte    `json:"note,omitempty"` // a voice note nobody has heard yet
	For  string    `json:"for,omitempty"`  // what the note answers
	At   time.Time `json:"at"`
	// Cut means Axon ended while they were still talking.
	Cut bool `json:"cut,omitempty"`
	// Begun means something was being done about it.
	Begun bool `json:"begun,omitempty"`
}

const (
	holdingLine = "I can't think right now, so I'm holding on to that. You'll hear from me as soon as I can."
	brokeLine   = "Your OpenRouter credit has run out, so I can't think. I'm holding on to that, and do it once there is credit again."
	keyLine     = "OpenRouter doesn't accept my key any more, so I can't think. Run axon setup on your computer to give me a new one. I'm holding on to that, and do it then."
)

var askAgain = 15 * time.Second // doubled each time, up to askAgainMost

// fromMost is how many names of what was handed over are remembered.
const fromMost = 100

const askAgainMost = 5 * time.Minute

func newPatient(ctx context.Context, file string, think func(context.Context, string) (string, error), hear func(context.Context, []byte) (string, error), tell func(string, func())) *patient {
	p := &patient{think: think, hear: hear, tell: tell, file: file, end: ctx, one: make(chan struct{}, 1), wake: make(chan struct{}, 1), gone: make(chan struct{})}
	kept, _ := atomicfile.Load[heldWords](file)
	p.kept = *kept
	go p.run(len(p.kept.Said) > 0, slices.Clone(p.kept.Answer))
	return p
}

// Ask is the user talking. An error's text can be told to them.
func (p *patient) Ask(ctx context.Context, text string) (string, error) {
	select {
	case p.one <- struct{}{}:
		defer func() { <-p.one }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	held := p.open()
	if len(held) > 0 && phone.IsStop(text) {
		p.change(func(k *heldWords) { k.Said = nil })
		return "Stopped. I let go of what you said before, too.", nil
	}
	now, before := heldWord{Text: text, At: time.Now()}, len(held)
	safe := p.change(func(k *heldWords) { k.Said = slices.Insert(k.Said, before, now) }) == nil
	held = append(held, now)
	saved := before
	if safe {
		saved++
	}
	answer, err := p.answer(ctx, held)
	var half *halfDone
	switch {
	case errors.Is(context.Cause(ctx), phone.ErrStopped):
		p.drop(0, saved)
		return "", phone.ErrStopped
	case err == nil:
		answer = strings.TrimSpace(answer)
		p.found(saved, answer)
		return answer, nil
	case ctx.Err() != nil: // Axon is ending: the next one goes on with it
		p.nudge()
		return "", err
	case errors.As(err, &half):
		p.drop(0, saved)
		return "", errors.New(whyNot(err))
	case !passes(err) || !safe:
		p.drop(before, saved)
		return "", errors.New(whyNot(err))
	}
	p.nudge()
	return holding(err), nil
}

// found lets go of the first held words, and keeps their answer until it is told.
func (p *patient) found(words int, answer string) {
	_ = p.change(func(k *heldWords) {
		k.Said = slices.Delete(k.Said, 0, min(words, len(k.Said)))
		if answer != "" {
			k.Answer = append(slices.Clone(k.Answer), answer)
		}
	})
}

// Got is called when an answer that Ask returned was told, or could not be.
// Then it comes like any late one.
func (p *patient) Got(answer string, told bool) {
	if told {
		p.told(answer)
	} else if p.end.Err() == nil {
		p.give(answer)
	}
}

func (p *patient) told(answer string) {
	_ = p.change(func(k *heldWords) {
		if i := slices.Index(k.Answer, answer); i >= 0 {
			k.Answer = slices.Delete(slices.Clone(k.Answer), i, i+1)
		}
	})
}

// begin is called before the first thing is done about what is being answered.
// From then on it is not done again from the start.
func (p *patient) begin() {
	p.mu.Lock()
	n := p.thinking
	p.mu.Unlock()
	p.begun(n)
}

func (p *patient) begun(n int) {
	_ = p.change(func(k *heldWords) {
		for i := range min(n, len(k.Said)) {
			k.Said[i].Begun = true
		}
	})
}

// drop lets go of the held words from one place to another. What came in after
// them is still to be answered.
func (p *patient) drop(from, to int) {
	_ = p.change(func(k *heldWords) {
		to = min(to, len(k.Said))
		k.Said = slices.Delete(k.Said, min(from, to), to)
	})
}

// open returns what is held and not begun. If Axon ended in the middle of doing
// something, the user hears that first.
func (p *patient) open() []heldWord {
	begun := func(w heldWord) bool { return w.Begun }
	whole := func(w heldWord) bool { return !w.Begun }
	if cut := slices.DeleteFunc(p.said(), whole); len(cut) > 0 {
		_ = p.change(func(k *heldWords) { k.Said = slices.DeleteFunc(k.Said, begun) })
		p.tell("I was cut off in the middle of what you asked: "+quoted(cut)+". Some of it may be done and some not. Ask me what is under way.", nil)
	}
	return p.said()
}

// KeepNote holds a voice note that could not be heard, and returns what to
// tell the user about it.
func (p *patient) KeepNote(ogg []byte, about string, why error) string {
	if !passes(why) {
		return whyNot(why)
	}
	if p.change(func(k *heldWords) { k.Said = append(k.Said, heldWord{Note: ogg, For: about, At: time.Now()}) }) != nil {
		return whyNot(why)
	}
	p.nudge()
	return holding(why)
}

// ServeHTTP is for the voice, which talks to the user in a process of its own.
// POST holds what it got no answer to; with ?from=NAME it may be sent again, and
// is held once. DELETE gives everything held back to it,
// to answer together with what the user says now.
func (p *patient) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		var said []heldWord
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<20)).Decode(&said) != nil || len(said) == 0 {
			http.Error(w, `expected [{"text": "...", "at": "..."}]`, http.StatusBadRequest)
			return
		}
		from := r.URL.Query().Get("from")
		if err := p.change(func(k *heldWords) {
			if from != "" {
				if slices.Contains(k.From, from) {
					return
				}
				k.From = append(slices.Clone(k.From[max(0, len(k.From)-fromMost+1):]), from)
			}
			k.Said = append(k.Said, said...)
		}); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		p.nudge()
		w.WriteHeader(http.StatusNoContent)
	case http.MethodDelete:
		said := []heldWord{}
		select {
		case p.one <- struct{}{}:
			said = append(said, p.open()...)
			p.drop(0, len(said))
			<-p.one
		default: // it is being answered this moment
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(said)
	default:
		http.Error(w, "POST or DELETE", http.StatusMethodNotAllowed)
	}
}

// heldThere reaches the daemon's patient from another process.
func heldThere(ctx context.Context, method, query string, say []heldWord) ([]heldWord, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	body, err := json.Marshal(say)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, localControlClient().BaseURL+"/v1/feedback/held"+query, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	res, err := netx.NewClient(netx.Options{Transport: netx.Machines}).Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		return nil, statusErr(res)
	}
	var said []heldWord
	if method == http.MethodDelete {
		err = json.NewDecoder(res.Body).Decode(&said)
	}
	return said, err
}

func (p *patient) nudge() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

// answer listens to what is still a voice note, and then thinks about it all.
func (p *patient) answer(ctx context.Context, held []heldWord) (string, error) {
	if err := hearAll(ctx, held, p.hear); err != nil {
		return "", err
	}
	p.mu.Lock()
	p.thinking = len(held)
	p.mu.Unlock()
	return p.think(ctx, inOne(held))
}

// halfSaid goes after words whose end nobody heard: half a wish can mean the
// opposite of the whole one.
const halfSaid = " [They were cut off here, in the middle of talking: the end is missing. Change nothing because of this one. Tell them how far you heard them, and ask how it goes on.]"

// hearAll writes out what is still sound. After an error held is as it was.
func hearAll(ctx context.Context, held []heldWord, hear func(context.Context, []byte) (string, error)) error {
	texts := make([]string, len(held))
	for i, s := range held {
		if s.Note == nil {
			continue
		}
		said, err := hear(ctx, s.Note)
		if err != nil {
			return err
		}
		if texts[i] = strings.TrimSpace(said); texts[i] == "" {
			texts[i] = "(a voice note that can't be made out: ask them what it was)"
		}
		if s.For != "" {
			texts[i] += " (this answers " + s.For + ")"
		}
		if s.Cut {
			texts[i] += halfSaid
		}
	}
	for i, text := range texts {
		if text != "" {
			held[i].Text, held[i].Note, held[i].For = text, nil, ""
		}
	}
	return nil
}

// run sleeps until something is held, and then tries until it is answered. What
// was left by an Axon that ended is tried at once.
func (p *patient) run(left bool, answers []string) {
	defer close(p.gone)
	for _, answer := range answers {
		p.give(answer)
	}
	if left {
		p.retry()
	}
	wait := askAgain
	for {
		var again <-chan time.Time
		if len(p.said()) > 0 {
			again = time.After(wait)
		} else {
			wait = askAgain
		}
		select {
		case <-p.end.Done():
			return
		case <-p.wake:
		case <-again:
			wait = max(min(2*wait, askAgainMost), min(p.retry(), askAgainMost))
		}
	}
}

// retry returns how long the model asks to be left alone.
func (p *patient) retry() time.Duration {
	p.one <- struct{}{}
	defer func() { <-p.one }()
	held := p.open()
	if len(held) == 0 {
		return 0
	}
	answer, err := p.answer(p.end, held)
	var he *httpStatusErr
	var half *halfDone
	switch {
	case err == nil:
		if answer = strings.TrimSpace(answer); answer == "" {
			answer = "What you asked for is done."
		}
		p.found(len(held), answer)
		p.give(answer)
	case p.end.Err() != nil: // the next Axon goes on with it
	case errors.As(err, &half):
		p.begun(len(held))
		p.open()
	case !passes(err):
		p.drop(0, len(held))
		p.tell("I never got to what you asked: "+quoted(held)+". Nothing was done.", nil)
		p.tell(whyNot(err), nil)
	case errors.As(err, &he):
		return he.after
	}
	return 0
}

func (p *patient) give(answer string) {
	p.tell(answer, func() { p.told(answer) })
}

// quoted is what was said, short enough to hear.
func quoted(held []heldWord) string {
	what := []rune(held[0].Text)
	if len(what) > 100 {
		what = append(what[:100], '…')
	}
	line := "“" + string(what) + "”"
	if held[0].Note != nil {
		line = "your voice note"
	}
	if n := len(held) - 1; n > 0 {
		line += fmt.Sprintf(", and %d more", n)
	}
	return line
}

func (p *patient) said() []heldWord {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]heldWord(nil), p.kept.Said...)
}

// change edits what is held. An error means the change is not safe on disk, and
// it is then not made.
func (p *patient) change(edit func(*heldWords)) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	next := p.kept
	next.Said = slices.Clone(next.Said)
	edit(&next)
	same := func(a, b heldWord) bool { return a.Begun == b.Begun }
	if slices.EqualFunc(next.Said, p.kept.Said, same) && slices.Equal(next.Answer, p.kept.Answer) {
		return nil
	}
	b, err := json.Marshal(next)
	if err == nil {
		err = atomicfile.Save(p.file, b)
	}
	if err != nil && len(next.Said) > len(p.kept.Said) {
		return err
	}
	p.kept = next // letting go counts even when the disk is full
	return nil
}

// inOne is what is held as one request, so that later words can still
// change earlier ones.
func inOne(said []heldWord) string {
	if len(said) == 1 && time.Since(said[0].At) < time.Minute {
		return said[0].Text
	}
	var b strings.Builder
	b.WriteString("[The user said this while you could not be reached, oldest first. Later words can change or take back earlier ones. Do it now; what makes no sense any more this late, leave, and say so.]")
	for _, s := range said {
		when := "just now"
		if m := int(time.Since(s.At).Minutes()); m > 0 {
			when = fmt.Sprintf("%d min ago", m)
			if m >= 60 { // "tonight" meant that night
				when = fmt.Sprintf("%s, %d hours ago", s.At.Local().Format("Monday 2 January 15:04"), m/60)
			}
		}
		fmt.Fprintf(&b, "\n%s: %s", when, s.Text)
	}
	return b.String()
}

// passes is whether the reason there is no answer goes away without the user
// having to come back to Axon.
func passes(err error) bool {
	var half *halfDone
	if errors.As(err, &half) {
		return false
	}
	switch code := refusal(err); code {
	case http.StatusUnauthorized, http.StatusPaymentRequired, http.StatusTooManyRequests, http.StatusRequestTimeout:
		return true
	default:
		return code < 400 || code >= 500
	}
}

// refusal is the code OpenRouter answered with, or 0.
func refusal(err error) int {
	var he *httpStatusErr
	if errors.As(err, &he) {
		return he.code
	}
	return 0
}

// holding tells the user that they need not say it again.
func holding(err error) string {
	switch refusal(err) {
	case http.StatusPaymentRequired:
		return brokeLine
	case http.StatusUnauthorized:
		return keyLine
	}
	return holdingLine
}

// halfDone is a turn that was cut off after it had begun to do things.
type halfDone struct{ error }

func (h *halfDone) Unwrap() error { return h.error }
