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
	sound      func(kind int)
	show       func(s vstate)
	keyHeld    func() bool
	saveFailed func(wav []byte)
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
)

type vevent struct {
	kind  int
	op    uint64
	text  string
	err   error
	claim func() bool // news: asked right before it is spoken; false means the user has it
	pcm   []byte
	pl    voicePlayer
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
	held       []heldWord    // what got no answer yet
	heldWav    []byte        // and what was said after that, not made out yet
	heldAt     time.Time     // since when it waits, zero if nothing does
	againAt    time.Time     // when they are tried next
	againIn    time.Duration // and how long to wait after that
	byItself   bool          // this try is Axon's own
	released   int
	recWav     []byte // the recording in flight, until its text is delivered
	recText    string // transcript of recWav once STT completes
	failed     []byte // last recording that never got through, for retry
	failedText string // transcript of failed recording (skips re-STT on retry)
	player     voicePlayer
	playAt     time.Time
	last       []byte  // last spoken audio, for replay
	line       vevent  // what is being spoken now
	lineFail   *vevent // last line that could not be spoken, for retry
	queue      []vevent
	errUntil   time.Time
	explaining atomic.Bool // the computer's own voice is speaking
	talks      atomic.Int64

	cacheMu sync.Mutex
	cache   map[[32]byte][]byte
	order   [][32]byte
}

func newVoiceCtl(p voicePorts) *voiceCtl {
	c := &voiceCtl{p: p, ev: make(chan vevent, 256), cache: map[[32]byte][]byte{}}
	return c
}

func (c *voiceCtl) get() vstate   { return vstate(c.state.Load()) }
func (c *voiceCtl) post(e vevent) { c.ev <- e }
func (c *voiceCtl) set(s vstate)  { c.state.Store(int32(s)); c.p.show(s) }
func (c *voiceCtl) speakLevel() float64 {
	if p := c.speaking.Load(); p != nil {
		return (*p).level()
	}
	return 0
}

func (c *voiceCtl) run() {
	for {
		// Nothing to watch, nothing to wake for: at rest only an event counts.
		var look <-chan time.Time
		if s := c.get(); s == vRecording || s == vError {
			look = time.After(25 * time.Millisecond)
		} else if s == vIdle && !c.againAt.IsZero() {
			look = time.After(max(time.Until(c.againAt), 0) + time.Millisecond)
		}
		select {
		case e := <-c.ev:
			if e.kind == evQuit {
				c.abort()
				if c.rec != nil {
					c.rec.finish()
				}
				return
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

// abort cancels whatever is in flight. An unsent recording is kept for retry.
func (c *voiceCtl) abort() {
	c.release()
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

// unanswered is for words that got no answer. If the reason passes by itself,
// they are kept and tried again, and the user is told so once.
func (c *voiceCtl) unanswered(err error) {
	quiet := c.byItself
	c.byItself = false
	if !passes(err) || (!c.heldAt.IsZero() && time.Since(c.heldAt) > holdFor) {
		if len(c.held) > 0 && c.recText != "" {
			c.recText = inOne(append(c.held, heldWord{Text: c.recText, At: time.Now()}))
		} else if len(c.held) > 0 {
			c.recText = inOne(c.held)
		}
		c.keepFailed() // for when the user asks for it again
		c.letGo()
		if passes(err) {
			c.fail("I never got to what you asked. My model couldn't be reached for hours. Nothing was done.")
		} else {
			c.fail(whyNot(err))
		}
		return
	}
	if c.recWav != nil {
		c.p.saveFailed(c.recWav)
	}
	if c.recText != "" {
		c.held = append(c.held, heldWord{Text: c.recText, At: time.Now()})
		c.heldWav = nil
	} else if c.recWav != nil {
		c.heldWav = c.recWav
	}
	c.recText, c.recWav, c.failed, c.failedText = "", nil, nil, ""
	if c.heldAt.IsZero() {
		c.heldAt, c.againIn = time.Now(), askAgain
	}
	wait := c.againIn
	var he *httpStatusErr
	if errors.As(err, &he) {
		wait = max(wait, min(he.after, askAgainMost))
	}
	c.againAt, c.againIn = time.Now().Add(wait), min(2*c.againIn, askAgainMost)
	if quiet {
		c.release()
		c.idle()
		return
	}
	c.fail(holdingLine)
}

// again tries what is held once more.
func (c *voiceCtl) again() {
	c.againAt = time.Now().Add(c.againIn) // should this try be broken off
	if c.heldWav != nil {
		c.transcribe(c.heldWav)
		return
	}
	c.op++
	c.recText = ""
	c.startRouting(inOne(c.held))
}

// letGo forgets what is held: it was answered, or the user said stop.
func (c *voiceCtl) letGo() {
	c.held, c.heldWav, c.heldAt, c.againAt, c.byItself = nil, nil, time.Time{}, time.Time{}, false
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
		if s == vRouting {
			c.letGo() // broken off by the user, and in memory as said
		}
		c.abort()
		c.op++
		r, err := c.p.startRec()
		if err != nil {
			fmt.Printf("microphone: %v\n", err)
			c.fail(noMic)
			return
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
			c.idle()
		}

	case evFile:
		if s == vIdle || s == vError {
			c.transcribe(e.pcm)
		}

	case evRetry: // fast-retry saved transcript first, else raw WAV, else failed TTS line
		if s != vIdle && s != vError {
			return
		}
		if !c.heldAt.IsZero() {
			c.again()
			return
		}
		if c.failedText != "" {
			txt := c.failedText
			c.failedText = ""
			c.failed = nil
			c.op++
			c.startRouting(txt)
		} else if c.failed != nil {
			wav := c.failed
			c.failed = nil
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
			c.unanswered(e.err)
			return
		}
		if strings.TrimSpace(e.text) == "" {
			c.recWav = nil
			c.recText = ""
			c.idle()
			return
		}
		if !c.heldAt.IsZero() && phone.IsStop(e.text) {
			c.letGo()
			c.recWav = nil
			c.idle()
			return
		}
		c.recText = e.text
		c.startRouting(inOne(append(slices.Clone(c.held), heldWord{Text: e.text, At: time.Now()})))

	case evSpeak:
		c.queue = append(c.queue, e)
		c.queued.Store(int32(len(c.queue)))
		if s == vIdle {
			c.next()
		}

	case evAudio:
		if e.op != c.op || (s != vGenerating && s != vRouting) {
			e.pl.stop()
			return
		}
		if s == vRouting {
			c.letGo()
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
					c.letGo()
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
			}
			c.abort()
			c.fail(say)
			return
		}
		if s == vRouting {
			c.letGo()
		}
		c.recWav = nil
		c.recText = ""
		if s == vGenerating || s == vRouting { // nothing worth saying or ultra-short clip
			c.release()
			c.idle()
		}

	case evPlayed:
		if e.op == c.op && (s == vPlaying || s == vPaused) {
			c.player = nil
			c.speaking.Store(nil)
			c.release()
			c.idle()
		}

	case evPlayPause:
		switch s {
		case vPlaying:
			c.player.pause()
			c.set(vPaused)
		case vPaused:
			c.player.resume()
			c.set(vPlaying)
		}

	case evStop:
		if s == vGenerating || s == vPlaying || s == vPaused || s == vError {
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

func (c *voiceCtl) startRouting(said string) {
	ctx, cancel := context.WithTimeout(context.Background(), routeLimit)
	c.cancel = cancel
	c.set(vRouting)
	op := c.op
	go func() {
		pcm, err := c.p.streamTurn(ctx, said, func(pl voicePlayer) {
			c.post(vevent{kind: evAudio, op: op, pl: pl})
		})
		c.post(vevent{kind: evGenDone, op: op, pcm: pcm, err: err})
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
	case vIdle:
		if !c.againAt.IsZero() && time.Now().After(c.againAt) {
			c.byItself = true
			c.again()
		}
	case vRecording:
		if c.rec.stalled() {
			pcm := c.rec.finish()
			c.rec = nil
			if audio.Voiced(pcm, voiceCaptureRate) {
				c.failed = audio.WAVBytes(pcm, voiceCaptureRate)
				c.p.saveFailed(c.failed)
				c.fail(micGone)
				return
			}
			c.fail(noMic)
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
		c.idle()
		return
	}
	c.byItself = false
	wav := audio.WAVBytes(audio.NormalizeGain(pcm), voiceCaptureRate)
	if c.heldWav != nil { // both are one request, in the order they were said
		wav = audio.WAVBytes(append(slices.Clone(c.heldWav[wavHeader:]), wav[wavHeader:]...), voiceCaptureRate)
	}
	c.transcribe(wav)
}

const wavHeader = 44 // bytes before the sound in what audio.WAVBytes makes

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
	go func() {
		text, err := c.p.stt(ctx, wav)
		c.post(vevent{kind: evHeard, op: op, text: text, err: err})
	}()
}

func (c *voiceCtl) next() {
	if c.get() != vIdle || len(c.queue) == 0 {
		return
	}
	e := c.queue[0]
	c.queue = c.queue[1:]
	c.queued.Store(int32(len(c.queue)))
	if e.claim != nil {
		c.speakNews(e)
		return
	}
	c.speak(e.text)
}

// speakNews speaks a line unless the user got it elsewhere meanwhile.
func (c *voiceCtl) speakNews(e vevent) {
	c.say(e.text, func(ctx context.Context, op uint64) {
		if !e.claim() {
			c.post(vevent{kind: evGenDone, op: op})
			return
		}
		c.generate(ctx, op, e.text)
	})
}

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
	go run(ctx, op)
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
