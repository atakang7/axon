package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/feedback"
)

// The Kara Delik acceptance cycles, run against fakes so they take
// milliseconds: no network, no devices.

type fakeRec struct {
	id   int
	dead atomic.Bool
}

func (r *fakeRec) finish() []byte {
	pcm := make([]byte, voiceCaptureRate*2/2) // 500 ms, every sample carries the id
	for i := 0; i < len(pcm); i += 2 {
		binary.LittleEndian.PutUint16(pcm[i:], uint16(16384+r.id))
	}
	return pcm
}
func (r *fakeRec) stalled() bool { return r.dead.Load() }

type fakePlayer struct {
	w       *world
	mu      sync.Mutex
	bytes   int
	ended   bool
	stopped bool
	paused  bool
	fin     chan struct{}
	once    sync.Once
}

func (p *fakePlayer) write(b []byte) { p.mu.Lock(); p.bytes += len(b); p.mu.Unlock() }
func (p *fakePlayer) end() {
	p.mu.Lock()
	p.ended = true
	paused := p.paused
	p.mu.Unlock()
	if !paused {
		go func() { time.Sleep(p.w.playFor); p.finish() }()
	}
}
func (p *fakePlayer) finish() {
	p.once.Do(func() { p.w.playing.Add(-1); close(p.fin) })
}
func (p *fakePlayer) pause() { p.mu.Lock(); p.paused = true; p.mu.Unlock() }
func (p *fakePlayer) resume() {
	p.mu.Lock()
	p.paused = false
	ended := p.ended
	p.mu.Unlock()
	if ended {
		go func() { time.Sleep(p.w.playFor); p.finish() }()
	}
}
func (p *fakePlayer) stop()                 { p.mu.Lock(); p.stopped = true; p.mu.Unlock(); p.finish() }
func (p *fakePlayer) level() float64        { return 0.5 }
func (p *fakePlayer) done() <-chan struct{} { return p.fin }

// world is the outside world as the controller sees it, with counters.
type world struct {
	t        *testing.T
	recs     atomic.Int32
	cur      *fakeRec
	sttDelay time.Duration
	sttFail  atomic.Bool
	sttHang  atomic.Bool
	ttsCalls atomic.Int32
	ttsFail  atomic.Bool
	playFor  time.Duration
	playing  atomic.Int32 // players audible at once
	maxPlay  atomic.Int32
	players  []*fakePlayer
	mu       sync.Mutex
	routed   map[int]int // recording id -> deliveries
	lastID   int
	order    error // first out-of-order delivery
}

func newWorld(t *testing.T) (*world, *voiceCtl) {
	w := &world{t: t, routed: map[int]int{}, sttDelay: time.Millisecond, playFor: 3 * time.Millisecond}
	c := newVoiceCtl(voicePorts{
		startRec: func() (voiceRec, error) {
			r := &fakeRec{id: int(w.recs.Add(1))}
			w.cur = r
			return r, nil
		},
		stt: func(ctx context.Context, wav []byte) (string, error) {
			if w.sttHang.Load() {
				<-ctx.Done()
				return "", ctx.Err()
			}
			select {
			case <-time.After(w.sttDelay):
			case <-ctx.Done():
				return "", ctx.Err()
			}
			if w.sttFail.Load() {
				return "", errors.New("offline")
			}
			return strconv.Itoa(int(binary.LittleEndian.Uint16(wav[44:])) - 16384), nil
		},
		streamTurn: func(_ context.Context, said string, _ func(voicePlayer)) ([]byte, error) {
			id, _ := strconv.Atoi(said)
			w.mu.Lock()
			w.routed[id]++
			if id < w.lastID && w.order == nil {
				w.order = fmt.Errorf("recording %d delivered after %d", id, w.lastID)
			}
			w.lastID = max(w.lastID, id)
			w.mu.Unlock()
			return nil, nil
		},
		tts: func(ctx context.Context, text string, out func([]byte)) error {
			w.ttsCalls.Add(1)
			if w.ttsFail.Load() {
				return errors.New("tts down")
			}
			for i := 0; i < 3; i++ {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(time.Millisecond):
				}
				out(make([]byte, playLead))
			}
			return nil
		},
		newPlayer: func(rate int) (voicePlayer, error) {
			p := &fakePlayer{w: w, fin: make(chan struct{})}
			if n := w.playing.Add(1); n > w.maxPlay.Load() {
				w.maxPlay.Store(n)
			}
			w.mu.Lock()
			w.players = append(w.players, p)
			w.mu.Unlock()
			return p, nil
		},
		sound:      func(int) {},
		show:       func(vstate) {},
		saveFailed: func([]byte) {},
	})
	ended := make(chan struct{})
	go func() { c.run(); close(ended) }()
	t.Cleanup(func() { c.post(vevent{kind: evQuit}); <-ended })
	return w, c
}

// waitFor waits until the state is s, failing after 1 s (a stuck state).
func waitFor(t *testing.T, c *voiceCtl, s vstate) time.Duration {
	t.Helper()
	start := time.Now()
	for c.get() != s {
		if time.Since(start) > 10*time.Second {
			t.Fatalf("stuck in %s, want %s", c.get(), s)
		}
		time.Sleep(100 * time.Microsecond)
	}
	return time.Since(start)
}

// settle waits until the controller has applied every posted event.
func settle(c *voiceCtl) {
	for len(c.ev) > 0 {
		time.Sleep(100 * time.Microsecond)
	}
	time.Sleep(2 * time.Millisecond)
}

func (w *world) check(t *testing.T) {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	for id, n := range w.routed {
		if n > 1 {
			t.Errorf("recording %d delivered %d times", id, n)
		}
	}
	if w.order != nil {
		t.Error("stale result:", w.order)
	}
	if w.maxPlay.Load() > 1 {
		t.Errorf("%d players overlapped", w.maxPlay.Load())
	}
}

// waitRouted waits until recording id was delivered, failing after 1 s.
func (w *world) waitRouted(t *testing.T, id int) {
	t.Helper()
	for start := time.Now(); ; time.Sleep(100 * time.Microsecond) {
		w.mu.Lock()
		n := w.routed[id]
		w.mu.Unlock()
		if n > 0 {
			return
		}
		if time.Since(start) > time.Second {
			t.Fatalf("recording %d never delivered", id)
		}
	}
}

// finishClip plays the current clip to its end, once all its audio is in.
func (w *world) finishClip(t *testing.T) {
	t.Helper()
	w.mu.Lock()
	p := w.players[len(w.players)-1]
	w.mu.Unlock()
	for start := time.Now(); ; time.Sleep(100 * time.Microsecond) {
		p.mu.Lock()
		ended := p.ended
		p.mu.Unlock()
		if ended {
			p.finish()
			return
		}
		if time.Since(start) > time.Second {
			t.Fatal("the clip's audio never finished arriving")
		}
	}
}

func talk(c *voiceCtl) {
	c.post(vevent{kind: evKeyDown})
	c.post(vevent{kind: evKeyUp})
}

func TestKaraDelikSTTCycles(t *testing.T) {
	w, c := newWorld(t)
	for i := 1; i <= 100; i++ {
		talk(c)
		w.waitRouted(t, i)
		waitFor(t, c, vIdle)
	}
	w.check(t)
}

func TestKaraDelikPlaybackCycles(t *testing.T) {
	w, c := newWorld(t)
	w.playFor = time.Hour // a clip ends only once the test has seen it playing
	for i := 0; i < 100; i++ {
		c.post(vevent{kind: evSpeak, text: "line " + strconv.Itoa(i%10)})
		waitFor(t, c, vPlaying)
		w.finishClip(t)
		waitFor(t, c, vIdle)
	}
	if n := w.ttsCalls.Load(); n != 10 {
		t.Errorf("tts called %d times for 10 distinct lines: cache missed", n)
	}
	// replay of the last answer starts at once
	start := time.Now()
	c.post(vevent{kind: evReplay})
	waitFor(t, c, vPlaying)
	if d := time.Since(start); d > 100*time.Millisecond {
		t.Errorf("replay took %s", d)
	}
	w.finishClip(t)
	waitFor(t, c, vIdle)
	// pause, resume, stop
	c.post(vevent{kind: evSpeak, text: "long"})
	waitFor(t, c, vPlaying)
	c.post(vevent{kind: evPlayPause})
	waitFor(t, c, vPaused)
	c.post(vevent{kind: evPlayPause})
	waitFor(t, c, vPlaying)
	c.post(vevent{kind: evStop})
	waitFor(t, c, vIdle)
	w.check(t)
}

func TestKaraDelikRapidKeys(t *testing.T) {
	w, c := newWorld(t)
	for i := 0; i < 100; i++ {
		switch i % 4 {
		case 0:
			talk(c)
		case 1: // auto-repeat
			c.post(vevent{kind: evKeyDown})
			c.post(vevent{kind: evKeyDown})
			c.post(vevent{kind: evKeyDown})
			c.post(vevent{kind: evKeyUp})
		case 2: // a shortcut, not talk
			c.post(vevent{kind: evKeyDown})
			c.post(vevent{kind: evChord})
			c.post(vevent{kind: evKeyUp})
		case 3: // play spam while recording is ignored
			c.post(vevent{kind: evKeyDown})
			c.post(vevent{kind: evPlayPause})
			c.post(vevent{kind: evPlayPause})
			c.post(vevent{kind: evKeyUp})
		}
	}
	waitFor(t, c, vIdle)
	settle(c)
	waitFor(t, c, vIdle)
	w.check(t)
	w.mu.Lock()
	n := len(w.routed)
	w.mu.Unlock()
	if n == 0 {
		t.Error("nothing was delivered")
	}
}

func TestKaraDelikInterruptions(t *testing.T) {
	w, c := newWorld(t)
	w.playFor = time.Hour // plays until interrupted
	for i := 0; i < 50; i++ {
		c.post(vevent{kind: evSpeak, text: "answer " + strconv.Itoa(i)})
		waitFor(t, c, vPlaying)
		w.mu.Lock()
		p := w.players[len(w.players)-1]
		w.mu.Unlock()
		c.post(vevent{kind: evKeyDown})
		waitFor(t, c, vRecording)
		if p.mu.Lock(); !p.stopped {
			t.Fatal("playback kept going under Right Ctrl")
		}
		p.mu.Unlock()
		c.post(vevent{kind: evKeyUp})
		waitFor(t, c, vIdle)
	}
	// Right Ctrl during transcription: old job dropped, never delivered late
	for i := 0; i < 20; i++ {
		w.sttHang.Store(true) // until the key is pressed again
		talk(c)
		waitFor(t, c, vTranscribing)
		c.post(vevent{kind: evKeyDown})
		waitFor(t, c, vRecording)
		w.sttHang.Store(false)
		c.post(vevent{kind: evKeyUp})
		waitFor(t, c, vIdle)
	}
	time.Sleep(30 * time.Millisecond)
	settle(c)
	w.check(t)
}

func TestKaraDelikFailures(t *testing.T) {
	sttLimit, errHold, firstAudio = 30*time.Millisecond, 20*time.Millisecond, 30*time.Millisecond
	defer func() { sttLimit, errHold, firstAudio = 10*time.Second, 3*time.Second, 10*time.Second }()
	w, c := newWorld(t)

	w.sttFail.Store(true) // offline: error, recording kept, retry delivers once
	talk(c)
	waitFor(t, c, vError)
	id := int(w.recs.Load())
	w.sttFail.Store(false)
	c.post(vevent{kind: evRetry})
	c.post(vevent{kind: evRetry}) // a second retry must not resend it
	w.waitRouted(t, id)
	waitFor(t, c, vIdle)
	settle(c)
	if w.routed[id] != 1 {
		t.Errorf("retried recording delivered %d times", w.routed[id])
	}

	w.sttHang.Store(true) // hard timeout
	start := time.Now()
	talk(c)
	waitFor(t, c, vError)
	if d := time.Since(start); d > sttLimit+time.Second {
		t.Errorf("hung transcription took %s to fail", d)
	}
	w.sttHang.Store(false)
	waitFor(t, c, vIdle)

	c.post(vevent{kind: evKeyDown}) // mic unplugged mid recording
	waitFor(t, c, vRecording)
	w.cur.dead.Store(true)
	waitFor(t, c, vError)
	if c.failed == nil {
		t.Error("the recording from the unplugged mic was not kept")
	}
	waitFor(t, c, vIdle)
	c.post(vevent{kind: evRetry})
	waitFor(t, c, vIdle)

	w.ttsFail.Store(true) // speech down: error, then retry speaks it
	c.post(vevent{kind: evSpeak, text: "x"})
	waitFor(t, c, vError)
	w.ttsFail.Store(false)
	c.post(vevent{kind: evRetry})
	waitFor(t, c, vPlaying)
	waitFor(t, c, vIdle)
	w.check(t)
}

// Spoken while the network is out: Axon says so once, tries by itself, and does
// it all in one go, with what was said since.
func TestSpokenWordsWaitForTheNetwork(t *testing.T) {
	hold := errHold
	errHold = 10 * time.Millisecond
	defer func() { errHold = hold }()
	m, start, _ := newSlowMind(t, time.Hour)
	srv := httptest.NewServer(&feedback.Router{Held: start()})
	defer srv.Close()
	t.Setenv("AXON_ENV_LISTEN", strings.TrimPrefix(srv.URL, "http://"))
	real := voicePortsFor(&voiceHub{})

	var mu sync.Mutex
	var sttErr, turnErr error
	var said, plain []string
	answered := make(chan string, 9)
	c := newVoiceCtl(voicePorts{
		startRec: func() (voiceRec, error) { return &testRec{pcm: loudPCM(250)}, nil },
		stt: func(context.Context, []byte) (string, error) {
			mu.Lock()
			defer mu.Unlock()
			said = append(said, "wish")
			return fmt.Sprintf("wish %d", len(said)), sttErr
		},
		streamTurn: func(_ context.Context, text string, _ func(voicePlayer)) ([]byte, error) {
			mu.Lock()
			defer mu.Unlock()
			if turnErr == nil {
				answered <- text
			}
			return nil, turnErr
		},
		plain:      func(_ context.Context, s string) { mu.Lock(); plain = append(plain, s); mu.Unlock() },
		newPlayer:  func(int) (voicePlayer, error) { return newFakeVoicePlayer(), nil },
		sound:      func(int) {},
		show:       func(vstate) {},
		saveFailed: func([]byte) {},
		keep:       real.keep,
		held:       real.held,
	})
	go c.run()
	defer c.post(vevent{kind: evQuit})
	speak := func() {
		c.post(vevent{kind: evKeyDown})
		waitState(t, c, vRecording)
		c.post(vevent{kind: evKeyUp})
	}
	set := func(a, b error) { mu.Lock(); sttErr, turnErr = a, b; mu.Unlock() }

	// Made out, not answered. What is said next brings it along, once.
	set(nil, noLine)
	speak()
	waitState(t, c, vError)
	set(nil, nil)
	speak()
	if got := <-answered; !strings.Contains(got, "wish 1") || !strings.Contains(got, "wish 2") {
		t.Errorf("not both wishes at once: %q", got)
	}
	waitState(t, c, vIdle)
	speak()
	if got := <-answered; got != "wish 3" {
		t.Errorf("answered again: %q", got)
	}
	waitState(t, c, vIdle)

	// Not even made out, and then the voice says no more: it is answered
	// without it, wherever the user is.
	set(noLine, nil)
	speak()
	waitState(t, c, vError)
	m.again(10 * time.Millisecond)
	start()
	m.hears(t, "done")
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.asked) != 1 || !strings.HasPrefix(m.asked[0], "heard RIFF") {
		t.Errorf("asked %.60q", m.asked)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(plain) != 2 || plain[0] != holdingLine || plain[1] != holdingLine {
		t.Errorf("said %q", plain)
	}
}

// The user talks again, or only brushes the key, while Axon is still busy with
// what they said first. Neither may cost them the first wish.
func TestTalkingAgainKeepsTheFirstWish(t *testing.T) {
	const listening, thinking = "while it listens", "while it thinks"
	for name, x := range map[string]struct {
		during string
		then   string // "", "talk", "shortcut", "cough", "stop", "quit"
		did    bool   // it had already done something
		want   string // what the brain is asked in the end
	}{
		"listening, more words":  {during: listening, then: "talk", want: "blue tests"},
		"listening, a shortcut":  {during: listening, then: "shortcut", want: "blue"},
		"listening, a cough":     {during: listening, then: "cough", want: "blue"},
		"listening, no mic":      {during: listening, then: "no mic", want: "blue"},
		"listening, stopped":     {during: listening, then: "stop"},
		"thinking, more words":   {during: thinking, then: "talk", want: stillOwed + "tests"},
		"done partly, more":      {during: thinking, then: "talk", did: true, want: "tests"}, // the conversation has what was done
		"thinking, a shortcut":   {during: thinking, then: "shortcut", want: "blue"},
		"thinking, a cough":      {during: thinking, then: "cough", want: "blue"},
		"done partly, shortcut":  {during: thinking, then: "shortcut", did: true},
		"listening, voice ended": {during: listening, then: "quit"},
		"thinking, voice ended":  {during: thinking, then: "quit"},
	} {
		t.Run(name, func(t *testing.T) {
			blue, tests := loudPCM(250), loudPCM(400)
			long := func(wav []byte) string {
				n := len(wav) / (voiceCaptureRate * 2 / 1000) // ms
				var said []string
				if n < 300 || n > 500 {
					said = append(said, "blue")
				}
				if n >= 300 {
					said = append(said, "tests")
				}
				return strings.Join(said, " ")
			}
			at := make(chan struct{}, 9)
			asked := make(chan string, 9)
			told := make(chan string, 9)
			next := make(chan []byte, 9) // what the microphone hears
			var once atomic.Bool
			hang := func(ctx context.Context) error {
				at <- struct{}{}
				<-ctx.Done()
				return ctx.Err()
			}
			said := &saidFile{dir: t.TempDir()}
			c := newVoiceCtl(voicePorts{
				startRec: func() (voiceRec, error) {
					pcm := <-next
					if pcm == nil {
						return nil, errors.New("no microphone")
					}
					return &testRec{pcm: pcm}, nil
				},
				stt: func(ctx context.Context, wav []byte) (string, error) {
					if x.during == listening && once.CompareAndSwap(false, true) {
						return "", hang(ctx)
					}
					return long(wav), nil
				},
				streamTurn: func(ctx context.Context, text string, _ func(voicePlayer)) ([]byte, error) {
					if x.during == thinking && once.CompareAndSwap(false, true) {
						err := hang(ctx)
						if x.did {
							err = &halfDone{err}
						}
						return nil, err
					}
					asked <- text
					return nil, nil
				},
				plain: func(_ context.Context, s string) { told <- s },
				sound: func(int) {}, show: func(vstate) {}, saveFailed: func([]byte) {},
				said: said,
			})
			ended := make(chan struct{})
			go func() { c.run(); close(ended) }()
			quit := func() { c.post(vevent{kind: evQuit}); <-ended }
			next <- blue
			talk(c)
			<-at
			switch x.then {
			case "talk":
				next <- tests
				talk(c)
			case "cough":
				next <- make([]byte, len(blue))
				talk(c)
			case "no mic":
				next <- nil
				talk(c)
			case "stop":
				c.post(vevent{kind: evStop})
			case "shortcut", "quit":
				next <- blue
				c.post(vevent{kind: evKeyDown})
				waitState(t, c, vRecording)
				if x.then == "quit" {
					quit()
					if len(said.left()) != 1 {
						t.Error("the first wish ended with the voice")
					}
					return
				}
				c.post(vevent{kind: evChord})
			}
			defer quit()
			if x.did && x.want == "" {
				select {
				case got := <-told:
					if !strings.Contains(got, "cut off partway") {
						t.Errorf("told %q", got)
					}
				case <-time.After(2 * time.Second):
					t.Fatal("not told that it was partly done")
				}
			}
			if x.want != "" {
				select {
				case got := <-asked:
					if got != x.want {
						t.Errorf("asked %q, want %q", got, x.want)
					}
				case <-time.After(2 * time.Second):
					t.Fatal("the first wish is lost")
				}
				waitState(t, c, vIdle)
			}
			time.Sleep(5 * time.Millisecond)
			if len(asked) > 0 {
				t.Errorf("asked once more: %q", <-asked)
			}
		})
	}
}
