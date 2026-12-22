// Package phone is the phone plugin of internal/feedback, over a Telegram chat
// that only the user's account can use.
//
// News arrives there when the user is not at the computer. Replying to a
// message is feedback on exactly that result, a thumbs-up approves it, and
// anything else said there is said to Axon. There is no app to install and
// nothing to open: no port, no address, no account of ours.
package phone

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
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
	// Away reports whether the user left the computer.
	Away func() bool
	// Link is the address of a result as seen from the phone, or "".
	Link func(feedback.News) string
	// Picture loads what a result looks like. Optional.
	Picture func(context.Context, feedback.News) []byte
	// File is where the pairing is kept, and Pictures where the photos and
	// files the user sends go.
	File, Pictures string
	Base           string // another Bot API server; default Telegram's own
	// Name is this machine, and Mine says whether it is the one to answer the
	// chat now, given the machine that was connected. Without Mine it always is.
	Name string
	Mine func(home string) bool

	serving atomic.Bool

	mu    sync.Mutex
	pair  Pairing
	notes map[string]string // what the voice notes heard so far say
	// sending is read-held from a message leaving until what it is about is
	// kept: the user can answer before Telegram's reply to us arrives.
	sending sync.RWMutex
}

// Pairing connects this machine to the user's chat.
type Pairing struct {
	Token string           `json:"token"`
	Chat  int64            `json:"chat"`
	After int64            `json:"after"`          // the last update that was handled
	Sent  map[int64]result `json:"sent,omitempty"` // message -> what it was about
	At    time.Time        `json:"at,omitzero"`    // when it was connected, or disconnected if Chat is 0
	Home  string           `json:"home,omitempty"` // the machine it was connected on
}

type result struct {
	Card    string `json:"card"`
	Machine string `json:"machine,omitempty"`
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
	albumWait   = time.Second
)

// Run serves the paired chat until ctx ends, and waits for a pairing if there
// is none yet.
func (p *Phone) Run(ctx context.Context) {
	for ctx.Err() == nil {
		p.mu.Lock()
		pair, err := p.ownLocked()
		p.pair = pair
		p.mu.Unlock()
		if err != nil || pair.Chat == 0 {
			sleep(ctx, lookEvery)
			continue
		}
		if !p.mine(pair) {
			sleep(ctx, turnEvery)
			continue
		}
		p.serving.Store(true)
		p.serve(ctx, Bot{Token: pair.Token, Base: p.Base}, pair)
		p.serving.Store(false)
	}
}

func (p *Phone) mine(pair Pairing) bool { return p.Mine == nil || p.Mine(pair.Home) }

// serve ends when the pairing changes, or when it is another machine's turn.
// What it is in the middle of then it finishes first.
func (p *Phone) serve(ctx context.Context, bot Bot, pair Pairing) {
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
			working.Go(func() { p.tell(ctx, turn, bot, pair.Chat, n) })
		})
	})
	after := pair.After
	for ctx.Err() == nil {
		ups, err := bot.poll(turn, after, pollFor)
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
		for len(ups) > 0 && inAlbum(ups[len(ups)-1]) { // more of it may be on its way
			more, err := bot.poll(ctx, ups[len(ups)-1].ID, albumWait)
			if err != nil || len(more) == 0 {
				break
			}
			ups = append(ups, more...)
		}
		for i := 0; i < len(ups); i++ {
			u := ups[i]
			for i+1 < len(ups) && inAlbum(u) && inAlbum(ups[i+1]) &&
				u.Message.Album == ups[i+1].Message.Album && u.Message.Chat.ID == ups[i+1].Message.Chat.ID {
				i++
				u.Message.rest = append(u.Message.rest, ups[i].Message)
			}
			after = ups[i].ID
			p.save(func(pr *Pairing) { pr.After = after }) // first: never do a thing twice
			switch {
			case u.Message != nil && u.Message.Chat.ID == pair.Chat:
				if last := p.heard(ctx, bot, u.Message, after); last > after {
					after = last // "stop" is about all that was said before it
					p.save(func(pr *Pairing) { pr.After = after })
					for i+1 < len(ups) && ups[i+1].ID <= after {
						i++
					}
				}
			case u.Reaction != nil && u.Reaction.Chat.ID == pair.Chat:
				p.reacted(ctx, bot, u.Reaction)
			}
		}
	}
}

func inAlbum(u update) bool { return u.Message != nil && u.Message.Album != "" }

// tell sends one piece of news, unless the user got it at the computer.
func (p *Phone) tell(ctx, turn context.Context, bot Bot, chat int64, n feedback.News) {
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
		err := p.sendAbout(result{Card: n.CardID, Machine: n.Machine}, func() (int64, error) {
			if len(png) > 0 {
				return bot.sendPhoto(ctx, chat, png, text)
			}
			return bot.send(ctx, chat, text, 0, false)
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

// heard answers one message. It returns the update of a "stop" that came
// meanwhile, or 0.
func (p *Phone) heard(ctx context.Context, bot Bot, m *message, after int64) (stopped int64) {
	text := strings.TrimSpace(m.Text + m.Caption)
	for _, r := range m.rest {
		text = strings.TrimSpace(text + " " + r.Caption)
	}
	say := func(line string, to int64) {
		// An answer took work to get: a short loss of the network must not eat it.
		for range 20 {
			if _, err := bot.send(ctx, m.Chat.ID, line, to, false); err == nil || refused(err) || ctx.Err() != nil {
				return
			}
			sleep(ctx, pause)
		}
	}
	if m.Voice != nil {
		if p.Hear == nil {
			say("I can't hear voice notes yet. Your keyboard's microphone works.", m.ID)
			return
		}
		said, err := p.words(ctx, bot, m.Voice.ID)
		if text = strings.TrimSpace(said); err != nil || text == "" {
			say("I couldn't make that out. Could you say it again?", m.ID)
			return
		}
	}
	if files := m.attached(); len(files) > 0 {
		var kept []string
		for _, f := range files {
			at, err := p.keep(ctx, bot, f)
			if err != nil {
				say("That file didn't come through. Telegram lets me have up to 20 MB. Could you send it again?", m.ID)
				return
			}
			kept = append(kept, at)
		}
		text = strings.TrimSpace(text + "\n\nThe user sent this with it: " + strings.Join(kept, ", "))
	}
	if strings.HasPrefix(text, "/start") {
		return
	}
	if text == "" {
		say("I can't do anything with that. Words, voice notes, pictures and files work.", m.ID)
		return
	}

	about, ok := result{}, false
	if m.ReplyTo != nil {
		about, ok = p.about(m.ReplyTo.ID)
	}
	if (ok && about.Card != "") || p.Ask == nil {
		got, err := p.Feedback.Say(ctx, feedback.Words{Text: text, CardID: about.Card, Machine: about.Machine})
		if err != nil {
			say(err.Error(), m.ID)
			return
		}
		if got.Card.Undone { // it happened just now: a thumb is too little to trust
			say(got.Line, m.ID)
			return
		}
		_ = bot.react(ctx, m.Chat.ID, m.ID, "👌")
		return
	}
	if m.ReplyTo != nil {
		// Too old to be linked to its result: the words still say what it is about.
		if was := strings.TrimSpace(m.ReplyTo.Text + m.ReplyTo.Caption); was != "" {
			text += "\n\nThe user was answering this message: " + was
		}
	}
	thinking, stop := context.WithCancel(ctx)
	bot.typing(thinking, m.Chat.ID)
	stopAt := make(chan int64, 1)
	go func() {
		at := p.stopWord(thinking, bot, m.Chat.ID, after)
		if at > 0 {
			stop()
		}
		stopAt <- at
	}()
	answer, err := p.Ask(thinking, text)
	stop()
	if stopped = <-stopAt; stopped > 0 {
		say("Stopped.", 0)
		return
	}
	if err != nil {
		say(err.Error(), m.ID)
		return
	}
	if answer = strings.TrimSpace(answer); answer != "" {
		say(answer, 0)
		return
	}
	_ = bot.react(ctx, m.Chat.ID, m.ID, "👌")
	return
}

// words is what a voice note says. It is listened to once: while an answer is
// made it is looked at for a "stop", and again when its turn comes.
func (p *Phone) words(ctx context.Context, bot Bot, note string) (string, error) {
	p.mu.Lock()
	said, ok := p.notes[note]
	p.mu.Unlock()
	if ok {
		return said, nil
	}
	ogg, err := bot.download(ctx, note)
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
func (p *Phone) stopWord(ctx context.Context, bot Bot, chat, after int64) int64 {
	tried := map[string]bool{} // a note that can't be made out is asked about later
	for ctx.Err() == nil {
		ups, err := bot.poll(ctx, after, pollFor)
		for _, u := range ups {
			if u.Message == nil || u.Message.Chat.ID != chat {
				continue
			}
			said := u.Message.Text
			if v := u.Message.Voice; v != nil && p.Hear != nil && !tried[v.ID] {
				tried[v.ID] = true
				said, _ = p.words(ctx, bot, v.ID)
			}
			if isStop(said) {
				return u.ID
			}
		}
		if err != nil || len(ups) > 0 { // what is waiting comes back at once
			sleep(ctx, stopEvery)
		}
	}
	return 0
}

var stopEvery = time.Second

func isStop(text string) bool {
	text = strings.NewReplacer("İ", "i", "I", "i", "ı", "i").Replace(text)
	switch strings.ToLower(strings.Trim(text, " \t\n.,!?…")) {
	case "stop", "stop it", "stop that", "cancel", "cancel that", "never mind", "nevermind", "forget it", "dur", "iptal", "iptal et", "vazgeç", "boşver", "boş ver", "birak":
		return true
	}
	return false
}

func (p *Phone) reacted(ctx context.Context, bot Bot, r *reaction) {
	about, ok := p.about(r.MessageID)
	if !ok || about.Card == "" || len(r.New) == 0 {
		return
	}
	switch r.New[len(r.New)-1].Emoji {
	case "👍", "❤", "🔥", "👏", "🎉", "👌", "💯", "🤩":
		if _, err := p.Feedback.Say(ctx, feedback.Words{Action: "approve", CardID: about.Card, Machine: about.Machine}); err != nil {
			_, _ = bot.send(ctx, r.Chat.ID, err.Error(), r.MessageID, false)
		}
	case "👎", "💩", "🤮", "😢", "🤬":
		_ = p.sendAbout(about, func() (int64, error) {
			return bot.send(ctx, r.Chat.ID, "What should change?", r.MessageID, true)
		})
	}
}

// keep stores a file the user sent, under its own name if it has one.
func (p *Phone) keep(ctx context.Context, bot Bot, f fileRef) (string, error) {
	data, err := bot.download(ctx, f.ID)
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
	if pair.Chat == 0 {
		return errors.New("no phone is connected")
	}
	info, err := os.Stat(path)
	switch {
	case err != nil:
		return err
	case !info.Mode().IsRegular():
		return errors.New("only a file can be sent")
	case info.Size() > 50<<20:
		return errors.New("Telegram takes files up to 50 MB")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	bot := Bot{Token: pair.Token, Base: p.Base}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".webp":
		if _, err = bot.sendPhoto(ctx, pair.Chat, data, ""); err == nil || !refused(err) {
			return err
		} // too large or too long for a picture
	}
	_, err = bot.sendFile(ctx, pair.Chat, filepath.Base(path), data)
	return err
}

// sendAbout sends a message and keeps what it is about.
func (p *Phone) sendAbout(r result, send func() (int64, error)) error {
	p.sending.RLock()
	defer p.sending.RUnlock()
	id, err := send()
	if err == nil {
		p.remember(id, r)
	}
	return err
}

func (p *Phone) about(msg int64) (result, bool) {
	if r, ok := p.kept(msg); ok {
		return r, ok
	}
	p.sending.Lock() // it may be a message that is just being sent
	p.sending.Unlock()
	return p.kept(msg)
}

func (p *Phone) kept(msg int64) (result, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	r, ok := p.pair.Sent[msg]
	return r, ok
}

func (p *Phone) remember(msg int64, r result) {
	p.save(func(pr *Pairing) {
		if pr.Sent == nil {
			pr.Sent = map[int64]result{}
		}
		pr.Sent[msg] = r
		for id := range pr.Sent { // Telegram counts up, so low numbers are old
			if id <= msg-keepSent {
				delete(pr.Sent, id)
			}
		}
	})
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

// Pair connects the first account that opens the link shown to it.
func Pair(ctx context.Context, bot Bot, file string, show func(link string)) error {
	name, err := bot.name(ctx)
	if err != nil {
		return err
	}
	secret := make([]byte, 16)
	if _, err := rand.Read(secret); err != nil {
		return err
	}
	code := hex.EncodeToString(secret)
	if err := Disconnect(file); err != nil { // the daemon lets go of the old chat
		return err
	}
	show("https://t.me/" + name + "?start=" + code)
	after := int64(0)
	for ctx.Err() == nil {
		ups, err := bot.poll(ctx, after, pollFor)
		if refused(err) {
			var e *apiError
			if errors.As(err, &e) && e.Code != 409 { // 409: the daemon is about to stop listening
				return err
			}
		}
		if err != nil {
			sleep(ctx, pause)
			continue
		}
		for _, u := range ups {
			after = u.ID
			m := u.Message
			if m == nil || m.Chat.Type != "private" || m.Text != "/start "+code {
				continue
			}
			if err := store(file, Pairing{Token: bot.Token, Chat: m.Chat.ID, After: after, At: time.Now().UTC().Round(0)}); err != nil {
				return err
			}
			_, err := bot.send(ctx, m.Chat.ID, "This is Axon. Tell me what you want, and I'll tell you when it's done.\n\nReply to a result to change it, or give it a 👍.", 0, false)
			return err
		}
	}
	return ctx.Err()
}

// Refused reports that Telegram answered no, and not that it was out of reach.
func Refused(err error) bool { return refused(err) }

// Connected reports whether a phone is connected.
func Connected(file string) bool {
	p, err := load(file)
	return err == nil && p.Token != "" && p.Chat != 0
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
