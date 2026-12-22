// Package phone is the phone plugin of internal/feedback, over a chat that only
// the user can use. Which chat that is, it does not know: see Chat.
//
// News arrives there when the user is not at the computer. Replying to a
// message is feedback on exactly that result, a thumbs-up approves it, and
// anything else said there is said to Axon. There is no app to install and
// nothing to open: no port, no address, no account of ours.
package phone

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/atakang7/axon/v2/internal/atomicfile"

	"github.com/atakang7/axon/v2/internal/feedback"
)

// Feedback is what the plugin needs from the shared piece.
type Feedback interface {
	Say(ctx context.Context, w feedback.Words) (feedback.Receipt, error)
	Claim(ctx context.Context, id int64) bool
	Listen(ctx context.Context, each func(feedback.News))
}

type Phone struct {
	Feedback Feedback
	// Ask passes words that are not about a result to Axon. Optional.
	Ask func(ctx context.Context, text string) (string, error)
	// Hear turns a voice note (Ogg Opus) into words. Optional.
	Hear func(ctx context.Context, ogg []byte) (string, error)
	// Keep holds on to a note that could not be heard because of why, and
	// returns what to tell the user. about says what the note answers. Optional.
	Keep func(ogg []byte, about string, why error) string
	// Away reports whether the user left the computer.
	Away func() bool
	// Link is the address of a result as seen from the phone, or "".
	Link func(feedback.News) string
	// Picture loads what a result looks like. Optional.
	Picture func(context.Context, feedback.News) []byte
	// File is where the pairing is kept, and Pictures where the photos and
	// files the user sends go.
	File, Pictures string
	Kinds          []Kind // the places this machine can reach a phone at
	// Name is this machine, and Mine says whether it is the one to answer the
	// chat now, given the machine that was connected. Without Mine it always is.
	Name string
	Mine func(home string) bool

	serving atomic.Bool

	mu    sync.Mutex
	pair  Pairing
	notes map[string]string // what the voice notes heard so far say
	busy  chan struct{}     // closed once the message being answered is answered
	// sending is read-held from a message leaving until what it is about is
	// kept: the user can answer before we hear that it arrived.
	sending sync.RWMutex
}

// Pairing connects this machine to the user's chat.
type Pairing struct {
	Kind  string            `json:"kind,omitempty"`
	Token string            `json:"token"`
	Chat  Address           `json:"chat"`
	After int64             `json:"after"`          // the mark of the last event that was handled
	Sent  map[string]result `json:"sent,omitempty"` // message -> what it was about
	At    time.Time         `json:"at,omitzero"`    // when it was connected, or disconnected without a Chat
	Home  string            `json:"home,omitempty"` // the machine it was connected on
}

type result struct {
	Card    string `json:"card"`
	Machine string `json:"machine,omitempty"`
	At      int64  `json:"at,omitempty"` // when it was sent, in milliseconds
}

const (
	keepSent  = 300 // messages that can still be replied to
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
		p.mu.Lock()
		pair, err := p.ownLocked()
		p.pair = pair
		p.mu.Unlock()
		chat := p.open(pair)
		if err != nil || chat == nil {
			sleep(ctx, lookEvery)
			continue
		}
		if !p.mine(pair) {
			sleep(ctx, turnEvery)
			continue
		}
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
	after := pair.After
	for ctx.Err() == nil {
		evs, err := chat.Next(turn, after, pollFor)
		if p.paired(pair) == no {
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
			p.save(func(pr *Pairing) { pr.After = after }) // first: never do a thing twice
			switch {
			case e.ID == "":
			case e.Feel != 0:
				p.felt(ctx, chat, e)
			default:
				if last := p.heard(ctx, chat, e); last > after {
					after = last
					p.save(func(pr *Pairing) { pr.After = after })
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

// tell sends one piece of news, unless the user got it at the computer.
func (p *Phone) tell(ctx, turn context.Context, chat Chat, n feedback.News) {
	p.afterAnswer(turn)
	for end := time.Now().Add(grace); turn.Err() == nil && !p.Away() && time.Now().Before(end); {
		sleep(turn, grace/30)
	}
	if turn.Err() != nil || !p.Feedback.Claim(ctx, n.ID) {
		return
	}
	text := n.Line
	if p.Link != nil {
		if u := p.Link(n); u != "" {
			text += "\n" + u
		}
	}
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
			return
		}
		if refused(err) {
			if len(png) == 0 {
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
func (p *Phone) heard(ctx context.Context, chat Chat, m Event) (stopped int64) {
	busy := make(chan struct{})
	defer close(busy)
	p.mu.Lock()
	p.busy = busy
	p.mu.Unlock()
	text := strings.TrimSpace(m.Text)
	say := func(line, to string) {
		// An answer took work to get: a short loss of the network must not eat it.
		for range 20 {
			if _, err := chat.Say(ctx, line, to, false); err == nil || refused(err) || ctx.Err() != nil {
				return
			}
			sleep(ctx, pause)
		}
	}
	if m.Voice != "" {
		if p.Hear == nil {
			say("I can't hear voice notes yet. Your keyboard's microphone works.", m.ID)
			return
		}
		said, err := p.words(ctx, chat, m.Voice)
		if err != nil && p.Keep != nil {
			if ogg, gone := chat.Fetch(ctx, m.Voice); gone == nil {
				say(p.Keep(ogg, p.answers(m), err), m.ID)
				return
			}
		}
		if text = strings.TrimSpace(said); err != nil || text == "" {
			say("I couldn't make that out. Could you say it again?", m.ID)
			return
		}
	}
	if len(m.Files) > 0 {
		var kept []string
		for _, f := range m.Files {
			at, err := p.keep(ctx, chat, f)
			if err != nil {
				l := chat.Limits()
				say(fmt.Sprintf("That file didn't come through. %s lets me have up to %d MB. Could you send it again?", l.Name, l.Takes), m.ID)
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
	if (ok && about.Card != "") || p.Ask == nil {
		got, err := p.Feedback.Say(ctx, feedback.Words{Text: text, CardID: about.Card, Machine: about.Machine})
		if err != nil {
			say(err.Error(), m.ID)
			return
		}
		if got.Card.Undone || got.Waiting { // a thumb would say too little
			say(got.Line, m.ID)
			return
		}
		_ = chat.Nod(ctx, m.ID)
		return
	}
	if m.ReplyTo != "" {
		// Too old to be linked to its result: the words still say what it is about.
		if was := strings.TrimSpace(m.Was); was != "" {
			text += "\n\nThe user was answering this message: " + was
		}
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
	if stopped = <-stopAt; stopped > 0 {
		say("Stopped.", "")
		return
	}
	if err != nil {
		say(err.Error(), m.ID)
		return
	}
	if answer = strings.TrimSpace(answer); answer != "" {
		say(answer, "")
		return
	}
	_ = chat.Nod(ctx, m.ID)
	return
}

// answers is what a message is an answer to, for someone who sees only that
// message. Empty if it is no answer.
func (p *Phone) answers(m Event) string {
	if m.ReplyTo == "" {
		return ""
	}
	var parts []string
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
			if e.Voice != "" && p.Hear != nil && !tried[e.Voice] {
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
	text = strings.NewReplacer("İ", "i", "I", "i", "ı", "i").Replace(text)
	switch strings.ToLower(strings.Trim(text, " \t\n.,!?…")) {
	case "stop", "stop it", "stop that", "cancel", "cancel that", "never mind", "nevermind", "forget it", "dur", "iptal", "iptal et", "vazgeç", "boşver", "boş ver", "birak":
		return true
	}
	return false
}

func (p *Phone) felt(ctx context.Context, chat Chat, e Event) {
	about, ok := p.about(e.ID)
	if !ok || about.Card == "" {
		return
	}
	if e.Feel < 0 {
		_ = p.sendAbout(about, func() (string, error) {
			return chat.Say(ctx, "What should change?", e.ID, true)
		})
		return
	}
	if _, err := p.Feedback.Say(ctx, feedback.Words{Action: "approve", CardID: about.Card, Machine: about.Machine}); err != nil {
		_, _ = chat.Say(ctx, err.Error(), e.ID, false)
	}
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
	p.mu.Lock()
	pair := p.pair
	p.mu.Unlock()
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
		if _, err = chat.Show(ctx, data, ""); err == nil || !refused(err) {
			return err
		} // too large or too long for a picture
	}
	_, err = chat.Give(ctx, filepath.Base(path), data)
	return err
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

func (p *Phone) kept(msg string) (result, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	r, ok := p.pair.Sent[msg]
	return r, ok
}

func (p *Phone) remember(msg string, r result) {
	r.At = time.Now().UnixMilli()
	p.save(func(pr *Pairing) {
		if pr.Sent == nil {
			pr.Sent = map[string]result{}
		}
		pr.Sent[msg] = r
		forget(pr.Sent)
	})
}

// forget lets go of all but the newest messages.
func forget(sent map[string]result) {
	if len(sent) <= keepSent {
		return
	}
	ids := slices.SortedFunc(maps.Keys(sent), func(a, b string) int {
		return cmp.Or(cmp.Compare(sent[b].At, sent[a].At), cmp.Compare(len(b), len(a)), cmp.Compare(b, a))
	})
	for _, id := range ids[keepSent:] {
		delete(sent, id)
	}
}

type answer int

const (
	unknown answer = iota // the file could not be read just now
	yes
	no
)

// paired reports whether the file still has this pairing.
func (p *Phone) paired(pair Pairing) answer {
	p.mu.Lock() // a file being replaced cannot be read on Windows
	defer p.mu.Unlock()
	return p.pairedLocked(pair)
}

func (p *Phone) pairedLocked(pair Pairing) answer {
	now, err := load(p.File)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return no
	case err != nil:
		return unknown
	case now.Token != pair.Token || now.Chat != pair.Chat:
		return no
	}
	return yes
}

func (p *Phone) save(change func(*Pairing)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	// A pairing made meanwhile must not be overwritten by the old one.
	if p.pairedLocked(p.pair) != yes {
		return
	}
	change(&p.pair)
	_ = store(p.File, p.pair)
}

// Connect connects the first who opens the link shown to them.
func Connect(ctx context.Context, k Kind, key, file string, show func(link string)) error {
	address, after, err := k.Join(ctx, key, func(link string) error {
		if err := Disconnect(file); err != nil { // the daemon lets go of the old chat
			return err
		}
		show(link)
		return nil
	})
	if err != nil {
		return err
	}
	if err := store(file, Pairing{Kind: k.Name, Token: key, Chat: Address(address), After: after, At: time.Now().UTC().Round(0)}); err != nil {
		return err
	}
	_, err = k.Open(key, address).Say(ctx, "This is Axon. Tell me what you want, and I'll tell you when it's done.\n\nReply to a result to change it, or give it a 👍.", "", false)
	return err
}

func refused(err error) bool { return errors.Is(err, ErrRefused) }

// Connected reports whether a phone is connected.
func Connected(file string) bool {
	p, err := load(file)
	return err == nil && p.Token != "" && p.Chat != ""
}

func load(file string) (Pairing, error) {
	var p Pairing
	data, err := atomicfile.Read(file)
	if err == nil {
		err = json.Unmarshal(data, &p)
	}
	return p, err
}

func store(file string, p Pairing) error {
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	return atomicfile.Write(file, data, 0o600)
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
