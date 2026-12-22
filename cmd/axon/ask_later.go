package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
	"github.com/atakang7/axon/v2/internal/netx"
	"github.com/atakang7/axon/v2/internal/phone"
)

// patient answers the user, and holds on to what they said while the model
// cannot be reached, so they never have to say it twice.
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

	mu   sync.Mutex
	kept heldWords
}

type heldWords struct {
	Said   []heldWord `json:"said,omitempty"`
	Answer string     `json:"answer,omitempty"` // found, and not told yet
}

type heldWord struct {
	Text string    `json:"text,omitempty"`
	Note []byte    `json:"note,omitempty"` // a voice note nobody has heard yet
	For  string    `json:"for,omitempty"`  // what the note answers
	At   time.Time `json:"at"`
}

const (
	holdFor     = 3 * time.Hour // later than this, a wish is mostly no longer one
	holdingLine = "I can't think right now, so I'm holding on to that. You'll hear from me as soon as I can."
)

var askAgain = 15 * time.Second // doubled each time, up to askAgainMost

const askAgainMost = 5 * time.Minute

func newPatient(ctx context.Context, file string, think func(context.Context, string) (string, error), hear func(context.Context, []byte) (string, error), tell func(string, func())) *patient {
	p := &patient{think: think, hear: hear, tell: tell, file: file, end: ctx, one: make(chan struct{}, 1), wake: make(chan struct{}, 1), gone: make(chan struct{})}
	if b, err := os.ReadFile(file); err == nil {
		_ = json.Unmarshal(b, &p.kept)
	}
	go p.run()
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
	held := p.said()
	if len(held) > 0 && phone.IsStop(text) {
		p.change(func(k *heldWords) { k.Said = nil })
		return "Stopped. I let go of what you said before, too.", nil
	}
	now := heldWord{Text: text, At: time.Now()}
	answer, err := p.answer(ctx, append(held, now))
	switch {
	case err == nil:
		p.change(func(k *heldWords) { k.Said = nil })
		return answer, nil
	case ctx.Err() != nil:
		if errors.Is(context.Cause(ctx), phone.ErrStopped) {
			p.change(func(k *heldWords) { k.Said = nil })
		}
		return "", err
	case !passes(err) || p.change(func(k *heldWords) { k.Said = append(k.Said, now) }) != nil:
		return "", errors.New(whyNot(err))
	}
	p.nudge()
	return holdingLine, nil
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
	return holdingLine
}

// ServeHTTP is for the voice, which talks to the user in a process of its own.
// POST holds what it got no answer to. DELETE gives everything held back to it,
// to answer together with what the user says now.
func (p *patient) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		var said []heldWord
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<20)).Decode(&said) != nil || len(said) == 0 {
			http.Error(w, `expected [{"text": "...", "at": "..."}]`, http.StatusBadRequest)
			return
		}
		if err := p.change(func(k *heldWords) { k.Said = append(k.Said, said...) }); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		p.nudge()
		w.WriteHeader(http.StatusNoContent)
	case http.MethodDelete:
		said := []heldWord{}
		select {
		case p.one <- struct{}{}:
			said = append(said, p.said()...)
			p.change(func(k *heldWords) { k.Said = nil })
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
func heldThere(ctx context.Context, method string, say []heldWord) ([]heldWord, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	body, err := json.Marshal(say)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, localControlClient().BaseURL+"/v1/feedback/held", bytes.NewReader(body))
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
	return p.think(ctx, inOne(held))
}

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
	}
	for i, text := range texts {
		if text != "" {
			held[i].Text, held[i].Note, held[i].For = text, nil, ""
		}
	}
	return nil
}

// run sleeps until something is held, and then tries until it is answered.
func (p *patient) run() {
	defer close(p.gone)
	p.mu.Lock()
	answer := p.kept.Answer
	p.mu.Unlock()
	if answer != "" {
		p.give(answer)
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
	held := p.said()
	if len(held) == 0 {
		return 0
	}
	if time.Since(held[0].At) > holdFor {
		p.giveUp(held, "my model couldn't be reached")
		return 0
	}
	answer, err := p.answer(p.end, held)
	var he *httpStatusErr
	switch {
	case p.end.Err() != nil:
	case err == nil:
		if answer = strings.TrimSpace(answer); answer == "" {
			answer = "What you asked for is done."
		}
		p.change(func(k *heldWords) { *k = heldWords{Answer: answer} })
		p.give(answer)
	case !passes(err):
		p.giveUp(held, "")
		p.tell(whyNot(err), nil)
	case errors.As(err, &he):
		return he.after
	}
	return 0
}

func (p *patient) give(answer string) {
	p.tell(answer, func() {
		p.change(func(k *heldWords) {
			if k.Answer == answer {
				k.Answer = ""
			}
		})
	})
}

func (p *patient) giveUp(held []heldWord, why string) {
	p.change(func(k *heldWords) { k.Said = nil })
	what := []rune(held[0].Text)
	if len(what) > 100 {
		what = append(what[:100], '…')
	}
	line := fmt.Sprintf("I never got to what you asked: “%s”", string(what))
	if held[0].Note != nil {
		line = "I never got to hear your voice note"
	}
	if n := len(held) - 1; n > 0 {
		line += fmt.Sprintf(", and %d more", n)
	}
	if why != "" {
		line += ". For hours " + why
	}
	p.tell(line+". Nothing was done.", nil)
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
	next := heldWords{append([]heldWord(nil), p.kept.Said...), p.kept.Answer}
	edit(&next)
	if len(next.Said) == len(p.kept.Said) && next.Answer == p.kept.Answer {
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
		}
		fmt.Fprintf(&b, "\n%s: %s", when, s.Text)
	}
	return b.String()
}

// passes is whether the reason there is no answer goes away by itself.
func passes(err error) bool {
	var half *halfDone
	if errors.As(err, &half) {
		return false
	}
	var he *httpStatusErr
	if errors.As(err, &he) && he.code >= 400 && he.code < 500 {
		return he.code == http.StatusTooManyRequests || he.code == http.StatusRequestTimeout
	}
	return true
}

// halfDone is a turn that was cut off after it had begun to do things.
type halfDone struct{ error }

func (h *halfDone) Unwrap() error { return h.error }
