// Package phone is the phone plugin of internal/feedback, over a chat that only
// the user can use. Which chat that is, it does not know: see Chat.
//
// News arrives there when the user is not at the computer. Replying to a
// message is feedback on exactly that result, a thumbs-up approves it, and
// anything else said there is said to Axon. There is no app to install and
// nothing to open: no port, no address, no account of ours.
package phone

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/atakang7/axon/v2/internal/letters"
	"github.com/atakang7/axon/v2/internal/stream"

	"github.com/atakang7/axon/v2/internal/feedback"
)

// Feedback is what the plugin needs from the shared piece.
type Feedback interface {
	Say(ctx context.Context, w feedback.Words) (feedback.Receipt, error)
	Claim(ctx context.Context, id int64) bool
	Told(id int64, reached bool)
	Listen(ctx context.Context, each func(feedback.News))
}

type Phone struct {
	Feedback Feedback
	// Ask passes words that are not about a result to Axon. Optional.
	Ask func(ctx context.Context, text string) (string, error)
	// Got hears whether an answer of Ask reached the user. Optional.
	Got func(answer string, reached bool)
	// Hear turns a voice note (Ogg Opus) into words. Optional.
	Hear func(ctx context.Context, ogg []byte) (string, error)
	// Keep holds on to a note that could not be heard because of why, and
	// returns what to tell the user. about says what the note answers. Optional.
	Keep func(ogg []byte, about string, why error) string
	// Shut tells the user elsewhere that nothing gets through to the chat, and
	// returns the news it made of that. Optional.
	Shut func() int64
	// Away reports whether the user left the computer.
	Away func() bool
	// Link is the address of a result as seen from the phone, or "".
	Link func(feedback.News) string
	// Picture loads what a result looks like. Optional.
	Picture func(context.Context, feedback.News) []byte
	// Known is where the pairing is kept, and Pictures where the photos and
	// files the user sends go.
	Known    *stream.Stream
	Pictures string
	Kinds    []Kind // the places this machine can reach a phone at
	// Name is this machine, and Mine says whether it is the one to answer the
	// chat now, given the machine that was connected. Without Mine it always is.
	Name string
	Mine func(home string) bool

	serving atomic.Bool
	ring    feedback.Ring

	mu     sync.Mutex
	wrote  map[string]Event  // the user's last messages, by ID
	notes  map[string]string // what the voice notes heard so far say
	busy   chan struct{}     // closed once the message being answered is answered
	shut   chan struct{}     // while the user has the chat blocked; closed once they are back
	notice int64             // the news that says so
	// sending is read-held from a message leaving until what it is about is
	// kept: the user can answer before we hear that it arrived.
	sending sync.RWMutex
}

// Pairing connects Axon to the user's chat.
type Pairing struct {
	Kind  string  `json:"kind,omitempty"`
	Token string  `json:"token"`
	Chat  Address `json:"chat"`
	Home  string  `json:"home,omitempty"` // the machine it was connected on
}

// result is what a message was about.
type result struct {
	Card    string `json:"card"`
	Machine string `json:"machine,omitempty"`
}

const (
	keepSent  = 60 * 24 * time.Hour // how long a message can be replied to
	keepFiles = 30 * 24 * time.Hour
)

var (
	grace     = time.Minute     // how long the computer has to tell the news first
	lookEvery = 5 * time.Second // how soon a new pairing is noticed
	pollFor   = 50 * time.Second
	pause     = 3 * time.Second // after a failed call

	typingEvery = 4 * time.Second
	turnEvery   = time.Second
)

// Run serves the paired chat until ctx ends, and waits for a pairing if there
// is none yet.
func (p *Phone) Run(ctx context.Context) {
	for ctx.Err() == nil {
		pair, err := p.paired()
		chat := p.open(pair)
		if err != nil || chat == nil {
			sleep(ctx, lookEvery)
			continue
		}
		if !p.mine(pair) {
			sleep(ctx, turnEvery)
			continue
		}
		p.opened() // another pairing is another chat
		p.serving.Store(true)
		p.serve(ctx, chat, pair)
		p.serving.Store(false)
	}
}

func (p *Phone) mine(pair Pairing) bool { return p.Mine == nil || p.Mine(pair.Home) }

// serve ends when the pairing changes, or when it is another machine's turn.
// What it is in the middle of then it finishes first.
func (p *Phone) serve(ctx context.Context, chat Chat, pair Pairing) {
	var working sync.WaitGroup
	defer working.Wait() // nothing is sent for a pairing after it ended
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	turn, over := context.WithCancel(ctx)
	defer over()
	if p.Mine != nil {
		working.Go(func() {
			for sleep(turn, turnEvery); turn.Err() == nil; sleep(turn, turnEvery) {
				if !p.mine(pair) {
					over()
				}
			}
		})
	}
	working.Go(func() {
		p.Feedback.Listen(turn, func(n feedback.News) {
			working.Go(func() { p.tell(ctx, turn, chat, n) })
		})
	})
	after := p.after(pair)
	for ctx.Err() == nil {
		evs, err := chat.Next(turn, after, pollFor)
		if now, err := p.paired(); err == nil && (now.Token != pair.Token || now.Chat != pair.Chat) {
			return
		}
		if turn.Err() != nil && ctx.Err() == nil {
			working.Wait()
			return
		}
		if err != nil {
			sleep(ctx, pause)
			continue
		}
		for _, e := range evs {
			if e.Mark <= after {
				continue // "stop" is about all that was said before it
			}
			after = e.Mark
			p.opened()
			// Before anything is done about it: never do a thing twice.
			handle := func() bool {
				if p.after(pair) >= e.Mark {
					return false // another machine was faster
				}
				p.handled(pair, e.Mark)
				return true
			}
			switch {
			case e.ID == "":
				handle()
			case e.Feel != 0:
				p.felt(ctx, chat, e, handle)
			default:
				after = max(after, p.heard(ctx, chat, e, handle))
				if ctx.Err() == nil && p.after(pair) < after {
					p.handled(pair, after)
				}
			}
		}
	}
}

// answerFirst is how long news waits for the answer the user is waiting for.
// Work can fail or finish before Axon has even said that it began.
const answerFirst = 10 * time.Second

func (p *Phone) afterAnswer(ctx context.Context) {
	p.mu.Lock()
	busy := p.busy
	p.mu.Unlock()
	if busy == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, answerFirst)
	defer cancel()
	select {
	case <-busy:
	case <-ctx.Done():
	}
}

func (p *Phone) shutNow() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.shut == nil {
		p.shut = make(chan struct{})
		if p.Shut != nil {
			p.notice = p.Shut()
		}
	}
}

func (p *Phone) opened() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.shut != nil {
		close(p.shut)
		p.shut = nil
	}
}

func (p *Phone) untilOpen(ctx context.Context) {
	p.mu.Lock()
	shut := p.shut
	p.mu.Unlock()
	if shut == nil {
		return
	}
	select {
	case <-shut:
	case <-ctx.Done():
	}
}

// tell sends one piece of news, unless the user got it at the computer.
func (p *Phone) tell(ctx, turn context.Context, chat Chat, n feedback.News) {
	p.afterAnswer(turn)
	for end := time.Now().Add(grace); turn.Err() == nil && !p.Away() && time.Now().Before(end); {
		sleep(turn, grace/30)
	}
	p.untilOpen(turn) // unclaimed, so the computer can tell it meanwhile
	p.mu.Lock()
	over := n.ID == p.notice // in the chat, it would be read once it is no longer so
	p.mu.Unlock()
	if turn.Err() != nil || over || !p.Feedback.Claim(ctx, n.ID) {
		return
	}
	text := n.Line
	if p.Link != nil {
		if u := p.Link(n); u != "" {
			text += "\n" + u
		}
	}
	sounds, reached := p.ring.Sounds(n, time.Now()), false
	if !sounds {
		chat = chat.Hushed()
	}
	defer func() {
		if sounds && !reached {
			p.ring.Missed()
		}
		p.Feedback.Told(n.ID, reached)
	}()
	var png []byte
	if p.Picture != nil && n.Picture != "" {
		png = p.Picture(ctx, n)
	}
	for ctx.Err() == nil {
		err := p.sendAbout(result{Card: n.CardID, Machine: n.Machine}, func() (string, error) {
			if len(png) > 0 {
				return chat.Show(ctx, png, text)
			}
			return chat.Say(ctx, text, "", false)
		})
		if err == nil {
			reached = true
			return
		}
		if errors.Is(err, ErrShut) {
			p.shutNow()
			return
		}
		if refused(err) {
			if len(png) == 0 {
				reached = true // it would refuse the same words again
				return
			}
			png = nil // the words matter more than the picture
			continue
		}
		sleep(ctx, pause)
	}
}

// heard answers one message. It returns the mark of a "stop" that came
// meanwhile, or 0.
func (p *Phone) heard(ctx context.Context, chat Chat, m Event, handle func() bool) (stopped int64) {
	busy := make(chan struct{})
	defer close(busy)
	p.mu.Lock()
	p.busy = busy
	p.mu.Unlock()
	text := strings.TrimSpace(m.Text)
	if !p.changed(m) {
		handle()
		return
	}
	if m.Edited {
		text = "I corrected a message I sent you before. It now says: " + text
	}
	say := func(line, to string) bool {
		// An answer took work to get: a short loss of the network must not eat it.
		err := insist(ctx, func() error {
			_, err := chat.Say(ctx, line, to, false)
			return err
		})
		return err == nil || refused(err)
	}
	steady := patient{chat}
	// again asks for it once more. If not even that can be said, the network is
	// what's missing, not the file: then it is true, and it is fetched again.
	again := func(line string) bool {
		_, err := chat.Say(ctx, line, m.ID, false)
		return err != nil && !refused(err) && !errors.Is(err, ErrShut) && ctx.Err() == nil
	}
	if m.Voice != "" {
		if p.Hear == nil {
			say("I can't hear voice notes yet. Your keyboard's microphone works.", m.ID)
			return
		}
		said, err := p.words(ctx, steady, m.Voice)
		if err != nil && p.Keep != nil {
			if ogg, gone := steady.Fetch(ctx, m.Voice); gone == nil {
				if !handle() {
					return
				}
				say(p.Keep(ogg, p.answers(m), err), m.ID)
				return
			}
		}
		said = strings.TrimSpace(said)
		if err != nil || said == "" {
			if again("I couldn't make that out. Could you say it again?") {
				return p.heard(ctx, chat, m, handle)
			}
			return
		}
		if text != "" { // written with it, or whose note it is
			said = text + "\n\nThe voice note says: " + said
		}
		text = said
	}
	if len(m.Files) > 0 {
		var kept []string
		for _, f := range m.Files {
			at, err := p.keep(ctx, steady, f)
			if err != nil {
				l := chat.Limits()
				if again(fmt.Sprintf("That file didn't come through. %s lets me have up to %d MB. Could you send it again?", l.Name, l.Takes)) {
					return p.heard(ctx, chat, m, handle)
				}
				return
			}
			kept = append(kept, at)
		}
		text = strings.TrimSpace(text + "\n\nThe user sent this with it: " + strings.Join(kept, ", "))
	}
	if text == "" {
		say("I can't do anything with that. Words, voice notes, pictures and files work.", m.ID)
		return
	}

	about, ok := result{}, false
	if m.ReplyTo != "" {
		about, ok = p.about(m.ReplyTo)
	}
	// Up to here nothing was changed, so if Axon ended meanwhile the next one does
	// it again.
	if (ok && about.Card != "") || p.Ask == nil {
		// Words about a result have a key: passed on again they count once.
		got, err := p.Feedback.Say(ctx, feedback.Words{Text: text, CardID: about.Card, Machine: about.Machine, About: strings.TrimSpace(m.Quote),
			Key: fmt.Sprintf("%s-%d", chat.Limits().Name, m.Mark)})
		if ctx.Err() != nil || !handle() {
			return
		}
		if err != nil {
			say(err.Error(), m.ID)
			return
		}
		if got.Tell { // a thumb would say too little
			say(got.Line, m.ID)
			return
		}
		_ = chat.Nod(ctx, m.ID)
		return
	}
	if m.ReplyTo != "" {
		// Too old to be linked to its result: the words still say what it is about.
		was := strings.TrimSpace(m.Was)
		if m.WasVoice != "" && p.Hear != nil {
			if said, err := p.words(ctx, steady, m.WasVoice); err == nil {
				was = strings.TrimSpace(was + "\n" + said)
			}
		}
		for _, f := range m.WasFiles {
			if at, err := p.keep(ctx, steady, f); err == nil {
				was = strings.TrimSpace(was + "\n" + at)
			}
		}
		if was != "" {
			text += "\n\nThe user was answering this message: " + was
		}
		if q := strings.TrimSpace(m.Quote); q != "" {
			text += "\n\nThe user picked this part of it: " + q
		}
	}
	if ctx.Err() != nil || !handle() {
		return
	}
	thinking, stop := context.WithCancelCause(ctx)
	chat.Typing(thinking)
	every := typingEvery
	go func() {
		for sleep(thinking, every); thinking.Err() == nil; sleep(thinking, every) {
			chat.Typing(thinking)
		}
	}()
	stopAt := make(chan int64, 1)
	go func() {
		at := p.stopWord(thinking, chat, m.Mark)
		if at > 0 {
			stop(ErrStopped)
		}
		stopAt <- at
	}()
	answer, err := p.Ask(thinking, text)
	stop(nil)
	stopped = <-stopAt
	answer = strings.TrimSpace(answer)
	got := func(told bool) {
		if p.Got != nil && answer != "" {
			p.Got(answer, told)
		}
	}
	if stopped > 0 {
		say("Stopped.", "")
		got(true)
		return
	}
	if err != nil {
		answer = err.Error() // that it didn't work must not get lost either
		got(say(answer, m.ID))
		return
	}
	if answer != "" {
		got(say(answer, ""))
		return
	}
	_ = chat.Nod(ctx, m.ID)
	return
}

// changed is false for an edit that left the words as they were: a chat may
// report those too.
func (p *Phone) changed(m Event) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	was, ok := p.wrote[m.ID]
	if m.Edited && ok && was.Mark != m.Mark && was.Text == m.Text {
		return false
	}
	if p.wrote == nil || len(p.wrote) > 50 {
		p.wrote = map[string]Event{}
	}
	p.wrote[m.ID] = m
	return true
}

// answers is what a message is an answer to, for someone who sees only that
// message. Empty if it is no answer.
func (p *Phone) answers(m Event) string {
	var parts []string
	if m.Voice != "" && m.Text != "" {
		parts = append(parts, fmt.Sprintf("what came with it: %q", m.Text))
	}
	if m.ReplyTo == "" {
		return strings.Join(parts, ", ")
	}
	if a, ok := p.about(m.ReplyTo); ok && a.Card != "" {
		parts = append(parts, fmt.Sprintf("result %s on %s", a.Card, a.Machine))
	}
	if was := strings.TrimSpace(m.Was); was != "" {
		parts = append(parts, fmt.Sprintf("the message %q", was))
	}
	return strings.Join(parts, ", ")
}

// words is what a voice note says. It is listened to once: while an answer is
// made it is looked at for a "stop", and again when its turn comes.
func (p *Phone) words(ctx context.Context, chat Chat, note string) (string, error) {
	p.mu.Lock()
	said, ok := p.notes[note]
	p.mu.Unlock()
	if ok {
		return said, nil
	}
	ogg, err := chat.Fetch(ctx, note)
	if err != nil {
		return "", err
	}
	if said, err = p.Hear(ctx, ogg); err != nil {
		return "", err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.notes == nil || len(p.notes) > 50 {
		p.notes = map[string]string{}
	}
	p.notes[note] = said
	return said, nil
}

// stopWord waits for the user to say stop, typed or spoken, while an answer is
// being made. What else they say meanwhile is left alone, and comes after.
func (p *Phone) stopWord(ctx context.Context, chat Chat, after int64) int64 {
	tried := map[string]bool{} // a note that can't be made out is asked about later
	for ctx.Err() == nil {
		evs, err := chat.Next(ctx, after, pollFor)
		for _, e := range evs {
			if e.ID == "" || e.Feel != 0 {
				continue
			}
			said := e.Text
			if e.Voice != "" && e.Text == "" && p.Hear != nil && !tried[e.Voice] {
				tried[e.Voice] = true
				said, _ = p.words(ctx, chat, e.Voice)
			}
			if IsStop(said) {
				return e.Mark
			}
		}
		if err != nil || len(evs) > 0 { // what is waiting comes back at once
			sleep(ctx, stopEvery)
		}
	}
	return 0
}

var stopEvery = time.Second

// ErrStopped is why an answer was broken off when the user said stop.
var ErrStopped = errors.New("the user said stop")

// IsStop is whether the user says to stop, and nothing else.
func IsStop(text string) bool {
	switch strings.Trim(letters.Lower(text), " \t\n.,!?…") {
	case "stop", "stop it", "stop that", "cancel", "cancel that", "never mind", "nevermind", "forget it", "dur", "iptal", "iptal et", "vazgeç", "boşver", "boş ver", "birak":
		return true
	}
	return false
}

// felt passes a thumb on: up is a yes, down asks what should change.
func (p *Phone) felt(ctx context.Context, chat Chat, e Event, handle func() bool) {
	about, ok := p.about(e.ID)
	if !ok || about.Card == "" {
		handle()
		return
	}
	if e.Feel < 0 {
		if handle() {
			_ = insist(ctx, func() error {
				return p.sendAbout(about, func() (string, error) {
					return chat.Say(ctx, "What should change?", e.ID, true)
				})
			})
		}
		return
	}
	// As with words: if Axon ends meanwhile the next one says it again, and the
	// key makes it count once.
	got, err := p.Feedback.Say(ctx, feedback.Words{Action: "approve", CardID: about.Card, Machine: about.Machine,
		Key: fmt.Sprintf("%s-%d", chat.Limits().Name, e.Mark)})
	if ctx.Err() != nil || !handle() {
		return
	}
	line := ""
	if err != nil {
		line = err.Error()
	} else if got.Tell {
		line = got.Line
	}
	if line != "" {
		_ = insist(ctx, func() error {
			_, err := chat.Say(ctx, line, e.ID, false)
			return err
		})
	}
}

// patient is a chat that tries again when what was sent can't be had just now.
type patient struct{ Chat }

func (c patient) Fetch(ctx context.Context, ref string) (data []byte, err error) {
	err = insist(ctx, func() error {
		data, err = c.Chat.Fetch(ctx, ref)
		return err
	})
	return data, err
}

// insist tries for a minute, unless the chat itself says no.
func insist(ctx context.Context, try func() error) (err error) {
	for i := range 20 {
		if i > 0 {
			sleep(ctx, pause)
		}
		if err = try(); err == nil || refused(err) || errors.Is(err, ErrShut) || ctx.Err() != nil {
			break
		}
	}
	return err
}

// keep stores a file the user sent, under its own name if it has one.
func (p *Phone) keep(ctx context.Context, chat Chat, f File) (string, error) {
	data, err := chat.Fetch(ctx, f.Ref)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(p.Pictures, 0o700); err != nil {
		return "", err
	}
	p.tidy()
	at := filepath.Join(p.Pictures, time.Now().Format("20060102-150405.000000")+cleanName(f.Name))
	return at, os.WriteFile(at, data, 0o600)
}

// cleanName is the end of a kept file's name: what the sender called it, with
// nothing in it that means something to a computer.
func cleanName(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune(".-_", r) {
			return r
		}
		return '-'
	}, filepath.Base(strings.ReplaceAll(name, `\`, "/")))
	if r := []rune(name); len(r) > 60 {
		name = string(r[len(r)-60:]) // the end says what kind of file it is
	}
	if name == "." || name == "-" || name == "" {
		return ".jpg"
	}
	return "-" + name
}

// tidy lets go of what was sent more than keepFiles ago.
func (p *Phone) tidy() {
	entries, _ := os.ReadDir(p.Pictures)
	for _, e := range entries {
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() && time.Since(info.ModTime()) > keepFiles {
			_ = os.Remove(filepath.Join(p.Pictures, e.Name()))
		}
	}
}

// Send gives the user a file from this computer, as a picture if it is one.
func (p *Phone) Send(ctx context.Context, path string) error {
	pair, _ := p.paired()
	chat := p.open(pair)
	if chat == nil {
		return errors.New("no phone is connected")
	}
	limits := chat.Limits()
	info, err := os.Stat(path)
	switch {
	case err != nil:
		return err
	case !info.Mode().IsRegular():
		return errors.New("only a file can be sent")
	case info.Size() > limits.Gives<<20:
		return fmt.Errorf("%s takes files up to %d MB", limits.Name, limits.Gives)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".webp":
		err = insist(ctx, func() error { _, err := chat.Show(ctx, data, ""); return err })
		if !refused(err) {
			return err
		} // too large or too long for a picture
	}
	return insist(ctx, func() error { _, err := chat.Give(ctx, filepath.Base(path), data); return err })
}

// sendAbout sends a message and keeps what it is about.
func (p *Phone) sendAbout(r result, send func() (string, error)) error {
	p.sending.RLock()
	defer p.sending.RUnlock()
	id, err := send()
	if err == nil {
		p.remember(id, r)
	}
	return err
}

func (p *Phone) about(msg string) (result, bool) {
	if r, ok := p.kept(msg); ok {
		return r, ok
	}
	p.sending.Lock() // it may be a message that is just being sent
	p.sending.Unlock()
	return p.kept(msg)
}

func (p *Phone) kept(msg string) (r result, ok bool) {
	pair, _ := p.paired()
	return r, p.Known.Get(pair.on("sent/"+msg), &r)
}

func (p *Phone) remember(msg string, r result) {
	pair, _ := p.paired()
	p.Known.KeepUntil(pair.on("sent/"+msg), r, time.Now().Add(keepSent))
}

// Connect connects the first who opens the link shown to them.
func Connect(ctx context.Context, k Kind, key string, known *stream.Stream, show func(link string)) error {
	address, after, err := k.Join(ctx, key, func(link string) error {
		if err := Disconnect(known); err != nil { // the daemon lets go of the old chat
			return err
		}
		show(link)
		return nil
	})
	if err != nil {
		return err
	}
	c := Pairing{Kind: k.Name, Token: key, Chat: Address(address)}
	if err := errors.Join(known.Say(c.on("after/"), after), known.Say(chatKey, c)); err != nil {
		return err
	}
	_, err = k.Open(key, address).Say(ctx, "This is Axon. Tell me what you want, and I'll tell you when it's done.\n\nReply to a result to change it, or give it a 👍.", "", false)
	return err
}

func refused(err error) bool { return errors.Is(err, ErrRefused) }

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
