package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/atakang7/axon/v2/internal/audio"
	"github.com/atakang7/axon/v2/internal/phone"
	"github.com/atakang7/axon/v2/internal/voice"
)

// voiceCtl is Axon Voice's single source of truth. Every input (keys, network
// results, playback ending) arrives as an event on one channel and is applied
// by one goroutine, so a state change is atomic and nothing else ever touches
// the interface. Each piece of async work carries the op id it was started
// under; when the op has moved on, its result is dropped unseen.
//
//	idle ─key down─▶ recording ─key up─▶ transcribing ─text─▶ routing ─done─▶ idle
//	                     │ empty/chord ▶ idle      │ fail ▶ error    └─say─▶ generating
//	idle ◀─finished/stop─ playing ◀──first audio── generating ◀─agent reply/replay
//	                      ▲  │ play/pause
//	                      └─ paused
//
// Key down from any state cancels what is running (keeping an unsent
// recording for retry) and starts a new capture.

type vstate int32

const (
	vIdle vstate = iota
	vRecording
	vTranscribing
	vRouting
	vGenerating
	vPlaying
	vPaused
	vError
)

func (s vstate) String() string {
	return [...]string{"idle", "recording", "transcribing", "routing", "generating", "playing", "paused", "error"}[s]
}

const (
	sndStart = iota
	sndEnd
	sndOK
	sndErr
)

// glimpse is too short to have understood news. Whoever begins to talk that
// soon was about to anyway, and did not mean to answer it.
const glimpse = time.Second

// Limits from the contract; variables so tests can shrink them.
var (
	recMax       = 10 * time.Minute
	errHold      = 3 * time.Second
	plainLimit   = 45 * time.Second
	sttLimit     = 20 * time.Second // after dispatch
	sttLongLimit = 90 * time.Second // clips over 30 s (multi-minute explanations)
	routeLimit   = 90 * time.Second // headroom for multi-tool actions + streaming TTS
	firstAudio   = 15 * time.Second
	streamQuiet  = 8 * time.Second
)

const (
	playLead = voiceSpeakRate * 2 * 150 / 1000   // 150 ms buffered before playback starts
	trimLead = voiceCaptureRate * 2 * 100 / 1000 // the start cue may bleed into the first 100 ms
)

type voiceRec interface {
	finish() []byte // stops capture, returns 16 kHz mono PCM
	stalled() bool  // the device stopped delivering audio (unplugged)
}

type voicePlayer interface {
	write(pcm []byte)
	end() // no more data: done closes once it has all played
	pause()
	resume()
	stop()
	level() float64 // loudness of what is audible right now, 0..1
	done() <-chan struct{}
}

// voicePorts are the outside world; Windows supplies the real ones, tests fakes.
type voicePorts struct {
	startRec   func() (voiceRec, error)
	warm       func() // open the API connection while the user speaks
	stt        func(ctx context.Context, wav []byte) (string, error)
	streamTurn func(ctx context.Context, said string, onPlayer func(voicePlayer)) ([]byte, error)
	tts        func(ctx context.Context, text string, out func([]byte)) error
	newPlayer  func(rate int) (voicePlayer, error)
	muted      func() bool // nobody would hear it; optional
	sound      func(kind int)
	show       func(s vstate)
	keyHeld    func() bool
	saveFailed func(wav []byte)
	// keep hands on what got no answer, to be answered when that is possible.
	// held takes back what waits there. Both are optional.
	keep func(said []heldWord) error
	held func(ctx context.Context) []heldWord
	said *saidFile // outlives the voice; optional
	// plain speaks with the computer's own voice, which needs no network, until
	// it is through or ctx ends. Optional.
	plain func(ctx context.Context, text string)
}

const (
	evKeyDown = iota
	evKeyUp
	evToggle // Copilot key: press to start, press again to send
	evChord  // another key went down while Right Ctrl was held: it was a shortcut
	evPlayPause
	evStop
	evReplay
	evRetry
	evSpeak // Axon Voice has a line to say (text)
	evFile  // transcribe this wav (pcm) as if just recorded
	evHeard
	evAudio
	evGenDone
	evPlayed
	evQuit
	evTell  // the news is ours to tell: say it (text)
	evRenew // a newer axon is in place: make room for it once nobody needs this one
)

type vevent struct {
	kind  int
	op    uint64
	text  string
	err   error
	told  func(reached bool)   // ends a claim
	claim func() bool          // news: asked right before it is spoken; false means the user has it
	page  func(open bool) bool // news: whether it has a page they have not seen yet, which reaches them without a speaker
	done  string               // news that something is done there: enough to say when there is much of it
	alone bool                 // news not to be told together with other news
	pcm   []byte
	pl    voicePlayer
	ctx   context.Context
	held  []heldWord // taken back, to be answered with text
}

type voiceCtl struct {
	p        voicePorts
	ev       chan vevent
	state    atomic.Int32
	queued   atomic.Int32
	speaking atomic.Pointer[voicePlayer] // now audible, for the HUD

	// owned by run()
	op         uint64
	cancel     context.CancelFunc
	rec        voiceRec
	recAt      time.Time
	recToggle  bool
	released   int
	recWav     []byte // the recording in flight, until its text is delivered
	recText    string // transcript of recWav once STT completes
	turn       *voiceTurn
	cut        *cutWish   // what the user was still owed when they began to talk again
	failed     []byte     // last recording that never got through, for retry
	failedText string     // what the brain was asked in vain (skips re-STT on retry)
	failedOwed []heldWord // said before the failed recording, and as unanswered
	owed       []heldWord // the same, while that recording is tried again
	player     voicePlayer
	playAt     time.Time
	last       []byte             // last spoken audio, for replay
	line       vevent             // what is being spoken now
	telling    func(reached bool) // ends the news being spoken
	lineFail   *vevent            // last line that could not be spoken, for retry
	queue      []vevent
	errUntil   time.Time
	explaining atomic.Bool // the computer's own voice is speaking
	talks      atomic.Int64
	restSince  time.Time
	rests      time.Duration // voiceRests
	looks      time.Duration // newerEvery
	newer      chan struct{} // closed once this voice made room for a newer one
	ended      chan struct{} // closed once run is over

	cacheMu sync.Mutex
	cache   map[[32]byte][]byte
	order   [][32]byte
}

func newVoiceCtl(p voicePorts) *voiceCtl {
	p = p.guarded()
	if p.said == nil {
		p.said = &saidFile{}
	}
	c := &voiceCtl{p: p, ev: make(chan vevent, 256), newer: make(chan struct{}), ended: make(chan struct{}), rests: voiceRests, looks: newerEvery, cache: map[[32]byte][]byte{}}
	return c
}

func (c *voiceCtl) get() vstate   { return vstate(c.state.Load()) }
func (c *voiceCtl) post(e vevent) { c.ev <- e }
func (c *voiceCtl) set(s vstate) {
	if s == vIdle || s == vError || s == vRecording && c.cut == nil {
		c.p.said.hold() // answered, handed on or let go of
	}
	c.restSince = time.Now()
	c.state.Store(int32(s))
	c.p.show(s)
}
func (c *voiceCtl) speakLevel() float64 {
	if p := c.speaking.Load(); p != nil {
		return (*p).level()
	}
	return 0
}

// quit ends run and waits until what was being said is kept. A sound device
// that hangs doesn't keep the program from ending.
func (c *voiceCtl) quit() {
	c.post(vevent{kind: evQuit})
	select {
	case <-c.ended:
	case <-time.After(2 * time.Second):
	}
}

func (c *voiceCtl) run() {
	defer close(c.ended)
	for {
		// Nothing to watch, nothing to wake for: at rest only an event counts.
		var look <-chan time.Time
		if s := c.get(); s == vRecording || s == vError {
			look = time.After(25 * time.Millisecond)
		}
		select {
		case e := <-c.ev:
			if e.kind == evQuit {
				c.heard(false)
				c.abort()
				if c.rec != nil {
					c.keepHalfSaid(c.rec.finish())
				}
				return
			}
			if e.kind == evRenew {
				if c.get() == vIdle && len(c.queue) == 0 && time.Since(c.restSince) >= c.rests {
					close(c.newer)
					return
				}
				continue
			}
			c.handle(e)
		case <-look:
			c.watch()
		}
	}
}

func (c *voiceCtl) release() {
	if c.cancel != nil {
		c.cancel()
		c.cancel = nil
	}
}

// heard ends the news being spoken: whether the user got it. What they stopped
// or talked over they did get.
func (c *voiceCtl) heard(it bool) {
	if c.telling != nil {
		go c.telling(it)
		c.telling = nil
	}
}

// abort cancels whatever is in flight. An unsent recording is kept for retry.
func (c *voiceCtl) abort() {
	c.release()
	c.heard(c.player != nil)
	if s := c.get(); (s == vTranscribing || s == vRouting) && c.recWav != nil {
		c.failed = c.recWav
		c.p.saveFailed(c.recWav)
	}
	c.recWav = nil
	if c.player != nil {
		c.player.stop()
		c.player = nil
		c.speaking.Store(nil)
	}
}

func (c *voiceCtl) idle() {
	c.set(vIdle)
	c.next()
}

// unanswered is for words that got no answer. If the reason passes by itself
// they are handed on, and the answer reaches the user wherever they are then.
func (c *voiceCtl) unanswered(err error) {
	said := c.p.said.all()
	if passes(err) && c.p.keep != nil && c.p.keep(said) == nil {
		c.recText, c.recWav, c.failed, c.failedText, c.failedOwed = "", nil, nil, "", nil
		c.fail(holding(err))
		return
	}
	if c.recText != "" {
		c.recText = c.turn.text
	} else if n := len(said) - 1; n > 0 {
		c.failedOwed = slices.DeleteFunc(said[:n], func(w heldWord) bool { return w.Begun })
	}
	c.keepFailed() // for when the user asks for it again
	c.fail(whyNot(err))
}

// fail shows that something went wrong and says what, in a voice that works
// without the network.
func (c *voiceCtl) fail(say string) {
	c.release()
	c.p.sound(sndErr)
	c.errUntil = time.Now().Add(errHold)
	if c.p.plain != nil && say != "" {
		ctx, cancel := context.WithTimeout(context.Background(), plainLimit)
		c.cancel = cancel
		c.explaining.Store(true)
		c.talks.Add(1)
		mine := c.talks.Load()
		go func() {
			c.p.plain(ctx, say)
			if c.talks.Load() == mine {
				c.explaining.Store(false)
			}
		}()
	}
	c.set(vError)
}

const (
	noMic     = "I can't hear you. No microphone is working."
	noSpeaker = "I can't play that. No speaker is working."
	micGone   = "The microphone stopped while you were talking. I kept what I heard."
)

func (c *voiceCtl) handle(e vevent) {
	s := c.get()
	switch e.kind {
	case evKeyDown, evToggle:
		if s == vRecording {
			if e.kind == evToggle && c.recToggle {
				c.finishRec()
			}
			return // auto-repeat
		}
		switch s {
		case vTranscribing:
			c.cut = &cutWish{wav: c.recWav, turn: c.cutTurn()}
		case vRouting:
			c.cut = &cutWish{turn: c.turn}
		case vPlaying:
			if time.Since(c.playAt) < glimpse {
				c.heard(false)
			}
			c.cut = nil
		default:
			c.cut = nil
		}
		c.abort()
		c.op++
		r, err := c.p.startRec()
		if err != nil {
			fmt.Printf("microphone: %v\n", err)
			if !c.goOn() {
				c.fail(noMic)
			}
			return
		}
		if c.cut == nil {
			c.owed = nil
		}
		c.rec, c.recAt, c.recToggle, c.released = r, time.Now(), e.kind == evToggle, 0
		c.p.sound(sndStart)
		c.set(vRecording)
		if c.p.warm != nil {
			go c.p.warm()
		}

	case evKeyUp:
		if s == vRecording && !c.recToggle {
			c.finishRec()
		}

	case evChord:
		if s == vRecording && !c.recToggle {
			c.rec.finish()
			c.rec = nil
			if !c.goOn() {
				c.idle()
			}
		}

	case evFile:
		if s == vIdle || s == vError {
			c.owed = nil
			c.p.said.hold(heldWord{Note: e.pcm, At: time.Now()})
			c.transcribe(e.pcm)
		}

	case evRetry: // fast-retry saved transcript first, else raw WAV, else failed TTS line
		if s != vIdle && s != vError {
			return
		}
		if c.failedText != "" {
			txt := c.failedText
			c.failedText = ""
			c.failed, c.failedOwed, c.recText = nil, nil, txt
			c.op++
			w := heldWord{Text: txt, At: time.Now()}
			c.p.said.hold(w)
			c.route([]heldWord{w}, nil, false)
		} else if c.failed != nil {
			wav := c.failed
			c.owed = c.failedOwed
			c.failed, c.failedOwed = nil, nil
			c.p.said.hold(append(slices.Clone(c.owed), heldWord{Note: wav, At: time.Now()})...)
			c.transcribe(wav)
		} else if c.lineFail != nil {
			l := *c.lineFail
			c.lineFail = nil
			c.speak(l.text)
		}

	case evHeard:
		if e.op != c.op || s != vTranscribing {
			return
		}
		c.release()
		if e.err != nil {
			fmt.Printf("stt error: %v\n", e.err)
			c.cut, c.owed = nil, nil
			c.unanswered(e.err)
			return
		}
		if strings.TrimSpace(e.text) == "" {
			c.recWav = nil
			c.recText = ""
			c.p.said.swap()
			if !c.goOn() {
				c.idle()
			}
			return
		}
		cutOff, owed := c.cut != nil, c.owed
		c.cut, c.owed = nil, nil
		if len(e.held) > 0 && phone.IsStop(e.text) {
			c.recWav = nil
			c.idle()
			return
		}
		c.recText = e.text
		words := append(slices.Clone(e.held), heldWord{Text: e.text, At: time.Now()})
		c.p.said.swap(words...)
		c.route(append(owed, words...), nil, cutOff)

	case evSpeak:
		c.queue = append(c.queue, e)
		c.queued.Store(int32(len(c.queue)))
		if s == vIdle {
			c.next()
		}

	case evTell:
		if e.op == c.op && s == vGenerating {
			c.line = vevent{text: e.text}
			go c.generate(e.ctx, e.op, e.text)
		}

	case evAudio:
		if e.op != c.op || (s != vGenerating && s != vRouting) {
			e.pl.stop()
			return
		}
		c.recWav = nil
		c.recText = ""
		c.startPlayer(e.pl)

	case evGenDone:
		if e.op != c.op {
			return
		}
		if e.pcm != nil {
			c.last = e.pcm
		}
		if e.err != nil && (s == vGenerating || s == vRouting || s == vPlaying) {
			fmt.Printf("turn/audio error: %v\n", e.err)
			say := ""
			var unspoken *unspokenError
			if errors.As(e.err, &unspoken) {
				c.line = vevent{text: unspoken.text}
				c.recWav, c.recText = nil, ""
				if s == vRouting {
					s = vGenerating
				}
			}
			switch s {
			case vRouting:
				c.unanswered(e.err)
				return
			case vGenerating: // none of it was heard: the computer's own voice says it
				say = voice.Written(c.line.text)
				fallthrough
			default:
				l := c.line
				c.lineFail, c.failed, c.failedText = &l, nil, "" // retry is about what failed last
				c.heard(true)
			}
			c.abort()
			c.fail(say)
			return
		}
		c.recWav = nil
		c.recText = ""
		if s == vGenerating || s == vRouting { // nothing worth saying or ultra-short clip
			c.heard(true)
			c.release()
			c.idle()
		}

	case evPlayed:
		if e.op == c.op && (s == vPlaying || s == vPaused) {
			c.player = nil
			c.speaking.Store(nil)
			c.heard(true)
			c.release()
			c.idle()
		}

	case evPlayPause:
		switch s {
		case vPlaying:
			c.player.pause()
			c.heard(true)
			c.set(vPaused)
		case vPaused:
			c.player.resume()
			c.set(vPlaying)
		}

	case evStop:
		if s != vIdle && s != vRecording {
			c.cut = nil
			c.abort()
			c.idle()
		}

	case evReplay:
		if c.last == nil || s == vRecording || s == vTranscribing || s == vRouting {
			return
		}
		if (s == vPlaying || s == vPaused) && time.Since(c.playAt) < 400*time.Millisecond {
			return // a double click
		}
		c.abort()
		c.op++
		pl, err := c.p.newPlayer(voiceSpeakRate)
		if err != nil {
			c.fail(noSpeaker)
			return
		}
		pl.write(c.last)
		pl.end()
		c.startPlayer(pl)
	}
}

// voiceTurn is one time the brain was asked for something.
type voiceTurn struct {
	words []heldWord
	owes  bool          // it began while the one before it was cut off
	ended chan struct{} // closed once the rest is known
	text  string        // what the brain is asked
	asked bool          // the brain has it, so the conversation does
	pcm   []byte
	err   error

	mu     sync.Mutex
	behind *voiceTurn // the one before, while what came of it isn't known
}

// state is what came of a turn that has ended.
func (t *voiceTurn) state() (done, partly bool) {
	var half *halfDone
	var unspoken *unspokenError
	return t.err == nil || errors.As(t.err, &unspoken), errors.As(t.err, &half)
}

// settle waits until it is known what came of t, a turn before, and takes that
// from what the user is owed. One that doesn't end in time may have done
// something.
func (c *voiceCtl) settle(ctx context.Context, t *voiceTurn) error {
	last := t.words[len(t.words)-1]
	select {
	case <-t.ended:
	default:
		select {
		case <-t.ended:
		case <-ctx.Done():
			if ctx.Err() == context.DeadlineExceeded {
				c.p.said.settle(last, false)
			}
			return ctx.Err()
		}
	}
	if err := c.follow(ctx, t); err != nil { // it was cut off while it waited itself
		return err
	}
	if done, partly := t.state(); done || partly {
		c.p.said.settle(last, done)
	}
	return nil
}

// follow makes what t asks tell of the wish before it, if that is still owed.
func (c *voiceCtl) follow(ctx context.Context, t *voiceTurn) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	before := t.behind
	if before == nil {
		return nil
	}
	if err := c.settle(ctx, before); err != nil {
		return err
	}
	t.behind = nil
	if done, partly := before.state(); !t.owes || done || partly {
		return nil
	}
	if before.asked {
		t.text = stillOwed + t.text
	} else {
		t.text = before.text + "\n" + t.text
	}
	return nil
}

// cutWish is what the user broke off by talking again: a wish still being
// written down, one already being thought about, or first this and then that.
type cutWish struct {
	wav  []byte
	turn *voiceTurn
}

// goOn takes the wish that was cut off up again, for when nothing was said
// after all: a shortcut, a cough, a dead microphone.
func (c *voiceCtl) goOn() bool {
	cut := c.cut
	switch {
	case cut == nil:
		return false
	case cut.wav != nil:
		c.cut = cut.before()
		c.transcribe(cut.wav)
	default:
		c.cut = nil
		c.op++
		c.recText = cut.turn.words[len(cut.turn.words)-1].Text
		c.route(cut.turn.words, cut.turn, cut.turn.owes)
	}
	return true
}

// before is what was cut off before the wish still being written down.
func (w *cutWish) before() *cutWish {
	if w.turn == nil {
		return nil
	}
	return &cutWish{turn: w.turn}
}

func (c *voiceCtl) cutTurn() *voiceTurn {
	if c.cut == nil {
		return nil
	}
	return c.cut.turn
}

// recorded is the clip to write down. A wish that was cut off before it was
// written down comes first, so both are heard as one.
func (c *voiceCtl) recorded(pcm []byte) []byte {
	joined := c.cut != nil && c.cut.wav != nil
	if joined {
		first := c.cut.wav[min(wavHeader, len(c.cut.wav)):]
		pcm = slices.Concat(first, make([]byte, voiceCaptureRate), pcm) // half a second between
		c.cut = c.cut.before()
	}
	wav := audio.WAVBytes(pcm, voiceCaptureRate)
	note := heldWord{Note: wav, At: time.Now()}
	if joined {
		c.p.said.swap(note)
	} else {
		c.p.said.add(note)
	}
	return wav
}

const wavHeader = 44

// stillOwed goes before words said while the answer to the ones before them was
// still being thought about. The conversation has those.
const stillOwed = "[They said this while you were still thinking about what they said just before. You were cut off and nothing of that was done. Do it as well, unless these words change it or take it back.]\n"

// route asks the brain. again is the same turn, cut off: it is done anew only
// if nothing came of it.
func (c *voiceCtl) route(words []heldWord, again *voiceTurn, cutOff bool) {
	ctx, cancel := context.WithTimeout(context.Background(), routeLimit)
	c.cancel = cancel
	c.set(vRouting)
	op, before := c.op, c.turn
	t := &voiceTurn{words: words, owes: cutOff, text: inOne(words), ended: make(chan struct{})}
	if again == nil {
		t.behind = before
	}
	c.turn = t
	go func() {
		defer func() {
			close(t.ended)
			c.post(vevent{kind: evGenDone, op: op, pcm: t.pcm, err: t.err})
		}()
		if again == nil {
			t.err = c.follow(ctx, t) // so that the conversation is in order
		} else if t.err = c.settle(ctx, again); t.err == nil {
			done, partly := again.state()
			var unspoken *unspokenError
			switch {
			case errors.As(again.err, &unspoken):
				c.post(vevent{kind: evSpeak, text: unspoken.text})
				return
			case done || partly:
				t.pcm, t.err = again.pcm, again.err
				return
			}
			t.text = again.text
		}
		if t.err != nil {
			return
		}
		if t.err = ctx.Err(); t.err != nil {
			return
		}
		t.asked = true
		t.pcm, t.err = c.p.streamTurn(ctx, t.text, func(pl voicePlayer) {
			c.post(vevent{kind: evAudio, op: op, pl: pl})
		})
	}()
}

func (c *voiceCtl) keepFailed() {
	if c.recText != "" {
		c.failedText = c.recText
		c.recText = ""
	}
	if c.recWav != nil {
		c.failed = c.recWav
		c.p.saveFailed(c.recWav)
		c.recWav = nil
	}
}

func (c *voiceCtl) startPlayer(pl voicePlayer) {
	c.player, c.playAt = pl, time.Now()
	c.speaking.Store(&pl)
	c.set(vPlaying)
	op := c.op
	go func() {
		<-pl.done()
		c.post(vevent{kind: evPlayed, op: op})
	}()
}

// watch runs on a 25 ms tick: missed key releases, unplugged mics, limits.
func (c *voiceCtl) watch() {
	switch c.get() {
	case vRecording:
		if c.rec.stalled() {
			pcm := c.rec.finish()
			c.rec = nil
			if audio.Voiced(pcm, voiceCaptureRate) {
				// Half a sentence can mean the opposite: it is kept, not done.
				c.failed, c.failedText, c.failedOwed = audio.WAVBytes(pcm, voiceCaptureRate), "", nil
				c.p.saveFailed(c.failed)
				if c.goOn() {
					c.queue = append(c.queue, vevent{kind: evSpeak, text: micGone})
					c.queued.Store(int32(len(c.queue)))
				} else {
					c.fail(micGone)
				}
				return
			}
			if !c.goOn() {
				c.fail(noMic)
			}
			return
		}
		if time.Since(c.recAt) > recMax {
			c.finishRec()
			return
		}
		if !c.recToggle && c.p.keyHeld != nil {
			if c.p.keyHeld() {
				c.released = 0
			} else if c.released++; c.released >= 4 { // 100 ms and still up: the release was missed
				c.finishRec()
			}
		}
	case vError:
		if time.Now().After(c.errUntil) && !c.explaining.Load() {
			c.release()
			c.idle()
		}
	}
}

// keepHalfSaid keeps what the user was still saying when the voice ends, after
// what they were owed already.
func (c *voiceCtl) keepHalfSaid(pcm []byte) {
	c.rec = nil
	if len(pcm) > trimLead {
		pcm = pcm[trimLead:]
	}
	if audio.Voiced(pcm, voiceCaptureRate) {
		c.p.said.add(heldWord{Note: audio.WAVBytes(audio.NormalizeGain(pcm), voiceCaptureRate), At: c.recAt, Cut: true})
	}
}

func (c *voiceCtl) finishRec() {
	pcm := c.rec.finish()
	c.rec = nil
	c.p.sound(sndEnd)
	if len(pcm) > trimLead {
		pcm = pcm[trimLead:]
	}
	if !audio.Voiced(pcm, voiceCaptureRate) {
		levels := audio.FrameLevels(pcm, voiceCaptureRate)
		fmt.Printf("silent clip dropped: %.0f ms, loudest %.4f, floor %.4f\n", float64(len(pcm))/32, audio.QuantileLoudness(levels, 1), audio.QuantileLoudness(levels, 0.2))
		if !c.goOn() {
			c.idle()
		}
		return
	}
	c.transcribe(c.recorded(audio.NormalizeGain(pcm)))
}

func (c *voiceCtl) transcribe(wav []byte) {
	c.op++
	op := c.op
	limit := sttLimit
	if len(wav) > voiceCaptureRate*2*30 {
		limit = sttLongLimit
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	c.cancel, c.recWav, c.recText = cancel, wav, ""
	c.set(vTranscribing)
	cut := c.cutTurn()
	go func() {
		text, err := c.p.stt(ctx, wav)
		var held []heldWord
		if err == nil && strings.TrimSpace(text) != "" && c.p.held != nil {
			held = c.p.held(ctx)
		}
		if err != nil && cut != nil && ctx.Err() != context.Canceled { // it is handed on together with what is still owed
			wait, done := context.WithTimeout(context.Background(), sttLimit)
			_ = c.settle(wait, cut)
			done()
		}
		c.post(vevent{kind: evHeard, op: op, text: text, err: err, held: held})
	}()
}

func (c *voiceCtl) next() {
	if c.get() != vIdle || len(c.queue) == 0 {
		return
	}
	e := c.queue[0]
	c.queue = c.queue[1:]
	news := []vevent{e}
	if e.isDone() {
		var rest []vevent
		for _, q := range c.queue {
			if q.isDone() {
				news = append(news, q)
			} else {
				rest = append(rest, q)
			}
		}
		if len(news) >= manyNews {
			c.queue = rest
		} else {
			news = news[:1]
		}
	}
	c.queued.Store(int32(len(c.queue)))
	if e.claim != nil {
		c.speakNews(news)
		return
	}
	c.speak(e.text)
}

// speakerEvery is how often news looks for a speaker when there is none, or a
// muted one.
var speakerEvery = 20 * time.Second

// manyNews is from how many finished things on they are told in one sentence.
const manyNews = 3

func (e vevent) isDone() bool { return e.claim != nil && e.done != "" && !e.alone }

// oneBreath is what finished, in one sentence: how much and where. The rest is
// known to whoever they ask.
func oneBreath(news []vevent) string {
	if len(news) == 1 {
		return news[0].text
	}
	var where []string
	for _, e := range news {
		if !slices.Contains(where, e.done) {
			where = append(where, e.done)
		}
	}
	if n := len(where) - 1; n > 0 {
		where = []string{strings.Join(where[:n], ", "), where[n]}
	}
	return fmt.Sprintf("%d things are done in %s.", len(news), strings.Join(where, " and "))
}

// speakNews speaks news unless the user got it elsewhere meanwhile.
// Without a speaker, or with a muted one, it is not taken from a place that can reach them, and said
// here once there is one.
func (c *voiceCtl) speakNews(news []vevent) {
	told := func(reached bool) {
		for _, e := range news {
			e.told(reached)
		}
	}
	c.telling = told
	c.say(oneBreath(news), func(ctx context.Context, op uint64) {
		pl, err := c.p.newPlayer(voiceSpeakRate)
		if err == nil {
			pl.stop()
		}
		one := len(news) == 1
		if silent := err != nil || c.p.muted != nil && c.p.muted(); silent && !(one && news[0].hasPage()) {
			for _, e := range news {
				if e.alone = e.hasPage(); e.alone { // seen, then
					c.post(e)
				} else {
					time.AfterFunc(speakerEvery, func() { c.post(e) })
				}
			}
			c.post(vevent{kind: evGenDone, op: op})
			return
		}
		var ours []vevent
		for _, e := range news {
			if e.claim() {
				ours = append(ours, e)
			}
		}
		if len(ours) == 0 || ctx.Err() != nil {
			told(false)
			c.post(vevent{kind: evGenDone, op: op})
			return
		}
		if one && news[0].hasPage() { // many at once would bury the screen
			news[0].page(true)
		}
		c.post(vevent{kind: evTell, op: op, ctx: ctx, text: oneBreath(ours)})
	})
}

func (e vevent) hasPage() bool { return e.page != nil && e.page(false) }

func (c *voiceCtl) speak(text string) {
	c.say(text, func(ctx context.Context, op uint64) { c.generate(ctx, op, text) })
}

func (c *voiceCtl) say(text string, run func(ctx context.Context, op uint64)) {
	c.line = vevent{text: text}
	c.op++
	op := c.op
	ctx, cancel := context.WithCancel(context.Background())
	c.cancel = cancel
	c.set(vGenerating)
	go func() {
		var err error
		defer func() {
			if err != nil {
				c.post(vevent{kind: evGenDone, op: op, err: err})
			}
		}()
		defer broke("telling", &err)
		run(ctx, op)
	}()
}

// generate streams the line to the speaker, starting as soon as playLead bytes are in.
func (c *voiceCtl) generate(ctx context.Context, op uint64, text string) {
	post := func(e vevent) { e.op = op; c.post(e) }
	if strings.TrimSpace(text) == "" {
		post(vevent{kind: evGenDone})
		return
	}
	key := speechKey(text)
	if pcm := c.cached(key); pcm != nil {
		pl, err := c.p.newPlayer(voiceSpeakRate)
		if err != nil {
			post(vevent{kind: evGenDone, err: err})
			return
		}
		pl.write(pcm)
		pl.end()
		post(vevent{kind: evAudio, pl: pl})
		post(vevent{kind: evGenDone, pcm: pcm})
		return
	}
	gctx, gcancel := context.WithCancel(ctx)
	defer gcancel()
	watchdog := time.AfterFunc(firstAudio, gcancel)
	var all []byte
	var pl voicePlayer
	var perr error
	start := func() {
		if pl, perr = c.p.newPlayer(voiceSpeakRate); perr != nil {
			gcancel()
			return
		}
		pl.write(all)
		post(vevent{kind: evAudio, pl: pl})
	}
	err := c.p.tts(gctx, text, func(b []byte) {
		watchdog.Reset(streamQuiet)
		all = append(all, b...)
		switch {
		case pl != nil:
			pl.write(b)
		case len(all) >= playLead && perr == nil:
			start()
		}
	})
	watchdog.Stop()
	if err == nil && perr == nil && pl == nil && len(all) > 0 {
		start()
	}
	if err == nil {
		err = perr
	}
	if pl != nil {
		if err != nil {
			pl.stop()
		} else {
			pl.end()
		}
	}
	if err != nil {
		post(vevent{kind: evGenDone, err: err})
		return
	}
	c.store(key, all)
	post(vevent{kind: evGenDone, pcm: all})
}

func speechKey(text string) [32]byte {
	return sha256.Sum256([]byte(voiceSpeakModel + "\x00" + voiceIDRef() + "\x00pcm\x00" + text))
}

func (c *voiceCtl) cached(k [32]byte) []byte {
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	return c.cache[k]
}

func (c *voiceCtl) store(k [32]byte, pcm []byte) {
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	if _, ok := c.cache[k]; ok {
		return
	}
	c.cache[k] = pcm
	c.order = append(c.order, k)
	if len(c.order) > 64 {
		delete(c.cache, c.order[0])
		c.order = c.order[1:]
	}
}
