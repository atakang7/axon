package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// voiceCtl is Axon Voice's single source of truth. Every input (keys, network
// results, playback ending) arrives as an event on one channel and is applied
// by one goroutine, so a state change is atomic and nothing else ever touches
// the interface. Each piece of async work carries the op id it was started
// under; when the op has moved on, its result is dropped unseen.
//
//	idle ─key down─▶ recording ─key up─▶ transcribing ─text─▶ routing ─sent─▶ idle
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
	route      func(ctx context.Context, said string) (say string, sent bool, err error)
	streamTurn func(ctx context.Context, said string, onPlayer func(voicePlayer)) ([]byte, error)
	direct     func(ctx context.Context, report string) (string, error) // agent report to a spoken line, maybe ""
	tts        func(ctx context.Context, text string, out func([]byte)) error
	newPlayer  func(rate int) (voicePlayer, error)
	sound      func(kind int)
	show       func(s vstate)
	sent       func()
	keyHeld    func() bool
	saveFailed func(wav []byte)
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
	evSpeak // an agent reported back (report) or Axon Voice has a line (text)
	evFile  // transcribe this wav (pcm) as if just recorded
	evHeard
	evRouted
	evAudio
	evGenDone
	evPlayed
	evQuit
)

type vevent struct {
	kind   int
	op     uint64
	text   string
	err    error
	sent   bool
	report bool
	claim  func() bool // news: asked right before it is spoken; false means the user has it
	pcm    []byte
	pl     voicePlayer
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
	failed     []byte // last recording that never got through, for retry
	failedText string // transcript of failed recording (skips re-STT on retry)
	player     voicePlayer
	playAt     time.Time
	last       []byte  // last spoken audio, for replay
	line       vevent  // what is being spoken now
	lineFail   *vevent // last line that could not be spoken, for retry
	queue      []vevent
	errUntil   time.Time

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
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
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
		case <-tick.C:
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

func (c *voiceCtl) fail() {
	c.p.sound(sndErr)
	c.errUntil = time.Now().Add(errHold)
	c.set(vError)
}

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
		c.abort()
		c.op++
		r, err := c.p.startRec()
		if err != nil {
			c.fail()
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
			c.speak(l.text, l.report)
		}

	case evHeard:
		if e.op != c.op || s != vTranscribing {
			return
		}
		c.release()
		if e.err != nil {
			fmt.Printf("stt error: %v\n", e.err)
			c.keepFailed()
			c.fail()
			return
		}
		if strings.TrimSpace(e.text) == "" {
			c.recWav = nil
			c.recText = ""
			c.idle()
			return
		}
		c.recText = e.text
		c.startRouting(e.text)

	case evRouted:
		if e.op != c.op || s != vRouting {
			return
		}
		c.release()
		if e.err != nil {
			fmt.Printf("route error: %v\n", e.err)
			c.keepFailed()
			c.fail()
			return
		}
		c.recWav = nil // delivered: exactly once
		switch {
		case e.sent:
			c.p.sound(sndOK)
			c.p.sent()
			c.idle()
		case strings.TrimSpace(e.text) != "":
			c.speak(e.text, false)
		default:
			c.fail() // nobody to send it to
		}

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
			if s == vRouting {
				c.keepFailed()
			} else {
				l := c.line
				c.lineFail = &l
			}
			c.abort()
			c.fail()
			return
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
		if s == vGenerating || s == vPlaying || s == vPaused {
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
			c.fail()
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
	if c.p.streamTurn != nil {
		go func() {
			pcm, err := c.p.streamTurn(ctx, said, func(pl voicePlayer) {
				c.post(vevent{kind: evAudio, op: op, pl: pl})
			})
			c.post(vevent{kind: evGenDone, op: op, pcm: pcm, err: err})
		}()
		return
	}
	go func() {
		say, sent, err := c.p.route(ctx, said)
		c.post(vevent{kind: evRouted, op: op, text: say, sent: sent, err: err})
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
			if voiced(pcm) {
				c.failed = wavBytes(pcm, voiceCaptureRate)
				c.p.saveFailed(c.failed)
			}
			c.fail()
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
		if time.Now().After(c.errUntil) {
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
	if !voiced(pcm) {
		fmt.Printf("silent clip dropped: %.0f ms, loudest %.4f, floor %.4f\n", float64(len(pcm))/32, loudness(pcm, 1), loudness(pcm, 0.2))
		c.idle()
		return
	}
	c.transcribe(wavBytes(louder(pcm), voiceCaptureRate))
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
	c.speak(e.text, e.report)
}

// speakNews speaks a line unless the user got it elsewhere meanwhile.
func (c *voiceCtl) speakNews(e vevent) {
	c.say(e.text, func(ctx context.Context, op uint64) {
		if !e.claim() {
			c.post(vevent{kind: evGenDone, op: op})
			return
		}
		c.generate(ctx, op, e.text, false)
	})
}

func (c *voiceCtl) speak(text string, report bool) {
	c.say(text, func(ctx context.Context, op uint64) { c.generate(ctx, op, text, report) })
	c.line.report = report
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

// generate writes the line (for an agent report), then streams it to the
// speaker, starting as soon as playLead bytes are in.
func (c *voiceCtl) generate(ctx context.Context, op uint64, text string, report bool) {
	post := func(e vevent) { e.op = op; c.post(e) }
	if report {
		dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		line, err := c.p.direct(dctx, text)
		cancel()
		if err != nil {
			post(vevent{kind: evGenDone, err: err})
			return
		}
		text = line
	}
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

// voiced reports whether 16 kHz PCM holds at least ~120 ms of real sound.
// voiced reports whether a clip holds speech: at least 120 ms of 20 ms
// frames clearly above the clip's own noise floor. Relative, so a quiet
// built-in mic counts as much as a loud headset.
func voiced(pcm []byte) bool {
	lv := frameLevels(pcm)
	floor := loudness(pcm, 0.2)
	th := math.Min(0.01, math.Max(0.002, floor*3)) // loud enough always counts
	loud := 0
	for _, v := range lv {
		if v > th {
			if loud++; loud >= 6 {
				return true
			}
		}
	}
	return false
}

func frameLevels(pcm []byte) []float64 {
	const frame = voiceCaptureRate * 2 / 50 // 20 ms
	var lv []float64
	for i := 0; i+frame <= len(pcm); i += frame {
		lv = append(lv, pcmRMS(pcm[i:i+frame]))
	}
	return lv
}

// loudness is the q-quantile of the clip's 20 ms frame levels.
func loudness(pcm []byte, q float64) float64 {
	lv := frameLevels(pcm)
	if len(lv) == 0 {
		return 0
	}
	sort.Float64s(lv)
	return lv[int(q*float64(len(lv)-1))]
}

// louder lifts a quiet clip so its peak sits near half scale, at most 16x.
func louder(pcm []byte) []byte {
	peak := 0
	for i := 0; i+1 < len(pcm); i += 2 {
		v := int(int16(uint16(pcm[i]) | uint16(pcm[i+1])<<8))
		if v < 0 {
			v = -v
		}
		peak = max(peak, v)
	}
	if peak == 0 || peak >= 16384 {
		return pcm
	}
	g := math.Min(16, 16384/float64(peak))
	out := make([]byte, len(pcm))
	for i := 0; i+1 < len(pcm); i += 2 {
		v := int16(float64(int16(uint16(pcm[i])|uint16(pcm[i+1])<<8)) * g)
		out[i], out[i+1] = byte(v), byte(uint16(v)>>8)
	}
	return out
}

func pcmRMS(b []byte) float64 {
	var sum float64
	n := len(b) / 2
	for i := 0; i+1 < len(b); i += 2 {
		v := float64(int16(uint16(b[i])|uint16(b[i+1])<<8)) / 32768
		sum += v * v
	}
	if n == 0 {
		return 0
	}
	return math.Sqrt(sum / float64(n))
}
