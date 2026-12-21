//go:build windows

package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32    = windows.NewLazySystemDLL("user32.dll")
	winmm     = windows.NewLazySystemDLL("winmm.dll")
	hookEx    = user32.NewProc("SetWindowsHookExW")
	nextHk    = user32.NewProc("CallNextHookEx")
	getMsg    = user32.NewProc("GetMessageW")
	keybd     = user32.NewProc("keybd_event")
	keyState  = user32.NewProc("GetAsyncKeyState")
	inOpen    = winmm.NewProc("waveInOpen")
	inCount   = winmm.NewProc("waveInGetNumDevs")
	inMsg     = winmm.NewProc("waveInMessage")
	inPrep    = winmm.NewProc("waveInPrepareHeader")
	inUnpr    = winmm.NewProc("waveInUnprepareHeader")
	inAdd     = winmm.NewProc("waveInAddBuffer")
	inStart   = winmm.NewProc("waveInStart")
	inStop    = winmm.NewProc("waveInStop")
	inReset   = winmm.NewProc("waveInReset")
	inClose   = winmm.NewProc("waveInClose")
	outOpen   = winmm.NewProc("waveOutOpen")
	outPrep   = winmm.NewProc("waveOutPrepareHeader")
	outUnpr   = winmm.NewProc("waveOutUnprepareHeader")
	outWrite  = winmm.NewProc("waveOutWrite")
	outPause  = winmm.NewProc("waveOutPause")
	outResume = winmm.NewProc("waveOutRestart")
	outReset  = winmm.NewProc("waveOutReset")
	outClose  = winmm.NewProc("waveOutClose")
	outPos    = winmm.NewProc("waveOutGetPosition")
	playSnd   = winmm.NewProc("PlaySoundW")
)

const (
	vkRCtrl   = 0xA3
	vkF23     = 0x86 // the Copilot key sends Win+Shift+F23
	vkPlay    = 0xB3 // media play/pause, also headphone buttons
	vkStop    = 0xB2
	whKeyLL   = 13
	wmKeyDown = 0x100
	wmKeyUp   = 0x101
	wmSysDown = 0x104
	wmSysUp   = 0x105
)

var rctrlHeld atomic.Bool

type kbdHook struct {
	VK, Scan, Flags, Time uint32
	Extra                 uintptr
}

type waveFormat struct {
	Tag      uint16
	Channels uint16
	Rate     uint32
	ByteRate uint32
	Align    uint16
	Bits     uint16
	Size     uint16
}

type waveHdr struct {
	Data     uintptr
	Len      uint32
	Recorded uint32
	User     uintptr
	Flags    uint32
	Loops    uint32
	Next     uintptr
	Reserved uintptr
}

const hdrSize = unsafe.Sizeof(waveHdr{})

// recorder captures 16 kHz mono from the default microphone in 20 ms frames,
// feeding each frame's loudness and spectrum to the HUD as it arrives.
type recorder struct {
	h    uintptr
	hdrs [25]*waveHdr // 500 ms in flight
	bufs [25][]byte
	pcm  []byte
	last atomicTime // when the device last delivered a frame
	stop chan struct{}
	done chan struct{}
}

type atomicTime struct {
	mu sync.Mutex
	t  time.Time
}

func (a *atomicTime) set(t time.Time) { a.mu.Lock(); a.t = t; a.mu.Unlock() }
func (a *atomicTime) get() time.Time  { a.mu.Lock(); defer a.mu.Unlock(); return a.t }

// pickMic is the default microphone unless it is Bluetooth: opening a
// Bluetooth headset's mic drops its audio to hands-free quality, so then the
// first mic that is not Bluetooth (the built-in one) is used instead.
func pickMic() uintptr {
	const mapper = 0xFFFFFFFF
	var def, flags uint32 = mapper, 0
	inMsg.Call(mapper, 0x2015, uintptr(unsafe.Pointer(&def)), uintptr(unsafe.Pointer(&flags))) // DRVM_MAPPER_PREFERRED_GET
	n, _, _ := inCount.Call()
	if def == mapper || uintptr(def) >= n || !bluetoothMic(uintptr(def)) {
		return mapper
	}
	for i := uintptr(0); i < n; i++ {
		if !bluetoothMic(i) {
			return i
		}
	}
	return mapper
}

// bluetoothMic reports whether input device i sits on a Bluetooth bus.
func bluetoothMic(i uintptr) bool {
	var size uint32
	inMsg.Call(i, 0x080D, uintptr(unsafe.Pointer(&size)), 0) // DRV_QUERYDEVICEINTERFACESIZE
	if size == 0 {
		return false
	}
	buf := make([]uint16, size/2+1)
	inMsg.Call(i, 0x080C, uintptr(unsafe.Pointer(&buf[0])), uintptr(size)) // DRV_QUERYDEVICEINTERFACE
	path := strings.ToLower(windows.UTF16ToString(buf))
	return strings.Contains(path, "bthenum") || strings.Contains(path, "bthhfenum") || strings.Contains(path, "bthleenum")
}

func startRecording() (*recorder, error) {
	r := &recorder{stop: make(chan struct{}), done: make(chan struct{})}
	f := waveFormat{Tag: 1, Channels: 1, Rate: voiceCaptureRate, ByteRate: voiceCaptureRate * 2, Align: 2, Bits: 16}
	if rc, _, _ := inOpen.Call(uintptr(unsafe.Pointer(&r.h)), pickMic(), uintptr(unsafe.Pointer(&f)), 0, 0, 0); rc != 0 {
		return nil, fmt.Errorf("waveInOpen failed (%d): no microphone?", rc)
	}
	for i := range r.hdrs {
		r.bufs[i] = make([]byte, voiceCaptureRate*2/50) // 20 ms
		r.hdrs[i] = &waveHdr{Data: uintptr(unsafe.Pointer(&r.bufs[i][0])), Len: uint32(len(r.bufs[i]))}
		inPrep.Call(r.h, uintptr(unsafe.Pointer(r.hdrs[i])), hdrSize)
		inAdd.Call(r.h, uintptr(unsafe.Pointer(r.hdrs[i])), hdrSize)
	}
	r.last.set(time.Now())
	inStart.Call(r.h)
	go func() {
		defer close(r.done)
		next := 0
		for {
			h := r.hdrs[next]
			if h.Flags&1 != 0 { // WHDR_DONE
				frame := r.bufs[next][:h.Recorded]
				r.pcm = append(r.pcm, frame...)
				r.last.set(time.Now())
				micFrame(frame)
				select {
				case <-r.stop:
					return
				default:
				}
				h.Flags &^= 1
				inAdd.Call(r.h, uintptr(unsafe.Pointer(h)), hdrSize)
				next = (next + 1) % len(r.hdrs)
				continue
			}
			select {
			case <-r.stop:
				return
			case <-time.After(4 * time.Millisecond):
			}
		}
	}()
	return r, nil
}

func (r *recorder) stalled() bool { return time.Since(r.last.get()) > 600*time.Millisecond }

func (r *recorder) finish() []byte {
	close(r.stop)
	<-r.done
	inStop.Call(r.h)
	inReset.Call(r.h)
	for _, h := range r.hdrs {
		inUnpr.Call(r.h, uintptr(unsafe.Pointer(h)), hdrSize)
	}
	inClose.Call(r.h)
	runtime.KeepAlive(r.bufs)
	hud.setMic(0, 0, [6]float64{})
	return r.pcm
}

// micFrame measures one 20 ms frame: RMS, peak, and six bands (Goertzel).
func micFrame(frame []byte) {
	n := len(frame) / 2
	if n == 0 {
		return
	}
	x := make([]float64, n)
	var sum, peak float64
	for i := range x {
		v := float64(int16(binary.LittleEndian.Uint16(frame[2*i:]))) / 32768
		x[i] = v
		sum += v * v
		peak = math.Max(peak, math.Abs(v))
	}
	var bands [6]float64
	for k, f := range [6]float64{200, 400, 800, 1600, 3200, 6000} {
		w := 2 * math.Cos(2*math.Pi*f/voiceCaptureRate)
		var s1, s2 float64
		for _, v := range x {
			s1, s2 = v+w*s1-s2, s1
		}
		amp := math.Sqrt(math.Max(0, s1*s1+s2*s2-w*s1*s2)) / float64(n) * 2
		bands[k] = math.Min(1, amp*10)
	}
	hud.setMic(math.Sqrt(sum/float64(n)), peak, bands)
}

// wavePlayer streams 16-bit mono PCM to the default speaker. Pause, resume
// and stop act on the device at once.
type wavePlayer struct {
	mu      sync.Mutex
	h       uintptr
	rate    int
	hdrs    []*waveHdr
	bufs    [][]byte // the queued buffers, alive while the device reads them
	all     []byte   // everything written, for the loudness at the play head
	ended   bool
	stopped bool
	fin     chan struct{}
}

func openPlayer(rate int) (voicePlayer, error) {
	p := &wavePlayer{rate: rate, fin: make(chan struct{})}
	f := waveFormat{Tag: 1, Channels: 1, Rate: uint32(rate), ByteRate: uint32(rate * 2), Align: 2, Bits: 16}
	if rc, _, _ := outOpen.Call(uintptr(unsafe.Pointer(&p.h)), 0xFFFFFFFF, uintptr(unsafe.Pointer(&f)), 0, 0, 0); rc != 0 {
		return nil, fmt.Errorf("waveOutOpen failed (%d): no speaker?", rc)
	}
	go p.watch()
	return p, nil
}

func (p *wavePlayer) write(pcm []byte) {
	if len(pcm) == 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped {
		return
	}
	buf := append([]byte(nil), pcm...)
	h := &waveHdr{Data: uintptr(unsafe.Pointer(&buf[0])), Len: uint32(len(buf)), User: uintptr(len(p.all))}
	p.all = append(p.all, buf...)
	p.hdrs = append(p.hdrs, h)
	p.bufs = append(p.bufs, buf)
	outPrep.Call(p.h, uintptr(unsafe.Pointer(h)), hdrSize)
	outWrite.Call(p.h, uintptr(unsafe.Pointer(h)), hdrSize)
}

func (p *wavePlayer) end() { p.mu.Lock(); p.ended = true; p.mu.Unlock() }
func (p *wavePlayer) pause() {
	p.mu.Lock()
	outPause.Call(p.h)
	p.mu.Unlock()
}
func (p *wavePlayer) resume() {
	p.mu.Lock()
	outResume.Call(p.h)
	p.mu.Unlock()
}
func (p *wavePlayer) stop() {
	p.mu.Lock()
	if !p.stopped {
		p.stopped = true
		outReset.Call(p.h) // silent now
	}
	p.mu.Unlock()
}
func (p *wavePlayer) done() <-chan struct{} { return p.fin }

func (p *wavePlayer) level() float64 {
	var mt [3]uint32
	mt[0] = 4 // TIME_BYTES
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped {
		return 0
	}
	outPos.Call(p.h, uintptr(unsafe.Pointer(&mt[0])), 12)
	at := int(mt[1]) &^ 1
	win := p.rate * 2 / 50
	if at >= len(p.all) {
		return 0
	}
	return math.Min(1, pcmRMS(p.all[at:min(len(p.all), at+win)])*4)
}

// watch closes fin once everything written has played (or on stop) and frees the device.
func (p *wavePlayer) watch() {
	for {
		time.Sleep(10 * time.Millisecond)
		p.mu.Lock()
		over := p.stopped
		if p.ended && !over {
			over = true
			for _, h := range p.hdrs {
				if h.Flags&1 == 0 {
					over = false
					break
				}
			}
		}
		if over {
			outReset.Call(p.h)
			for _, h := range p.hdrs {
				outUnpr.Call(p.h, uintptr(unsafe.Pointer(h)), hdrSize)
			}
			outClose.Call(p.h)
			p.stopped = true
			p.mu.Unlock()
			close(p.fin)
			return
		}
		p.mu.Unlock()
	}
}

// Short local cues, built once, never part of a recording.
var cues = [4][]byte{
	sndStart: cue(60, 0.22, 880, 1320),
	sndEnd:   cue(60, 0.22, 1320, 880),
	sndOK:    cue(100, 0.2, 990, 1480),
	sndErr:   cue(150, 0.25, 300, 200),
}

// cue is a soft sine sweep from f0 to f1 Hz with faded edges, as a WAV.
func cue(ms int, gain, f0, f1 float64) []byte {
	const rate = 44100
	n := rate * ms / 1000
	pcm := make([]byte, 2*n)
	ph := 0.0
	for i := 0; i < n; i++ {
		t := float64(i) / float64(n)
		ph += 2 * math.Pi * (f0 + (f1-f0)*t) / rate
		env := math.Min(1, math.Min(t*12, (1-t)*6))
		binary.LittleEndian.PutUint16(pcm[2*i:], uint16(int16(math.Sin(ph)*env*gain*32767)))
	}
	return wavBytes(pcm, rate)
}

func playCue(kind int) {
	playSnd.Call(uintptr(unsafe.Pointer(&cues[kind][0])), 0, 0x0001|0x0004) // SND_ASYNC | SND_MEMORY
}

func playPCM(pcm []byte, rate int) {
	p, err := openPlayer(rate)
	if err != nil {
		return
	}
	p.write(pcm)
	p.end()
	<-p.done()
}

func voicePortsFor(j *voiceHub) voicePorts {
	return voicePorts{
		startRec: func() (voiceRec, error) {
			r, err := startRecording()
			if err != nil {
				return nil, err
			}
			return r, nil
		},
		warm: warmHTTP,
		stt: func(ctx context.Context, wav []byte) (string, error) {
			_, _, spool := j.ensureBrain(openPlayer)
			walID := spool.Begin(wav)
			txt, err := transcribe(ctx, j.key, wav)
			if err != nil {
				spool.Fail(walID, err)
				return "", err
			}
			spool.SaveTranscript(walID, txt)
			return txt, nil
		},
		route: j.route,
		streamTurn: func(ctx context.Context, said string, onPlayer func(voicePlayer)) ([]byte, error) {
			_, _, spool := j.ensureBrain(openPlayer)
			pcm, err := j.runStreamingTurn(ctx, said, openPlayer, onPlayer)
			if err != nil {
				spool.Fail("", err)
				return pcm, err
			}
			spool.Commit("")
			return pcm, nil
		},
		direct: j.direct,
		tts: func(ctx context.Context, text string, out func([]byte)) error {
			return speakStream(ctx, j.key, text, out)
		},
		newPlayer: openPlayer,
		sound:     playCue,
		show: func(s vstate) {
			fmt.Println(time.Now().Format("15:04:05.000"), s)
			hudShow(hudOf(s), 0)
		},
		sent:       func() { hudShow(hudSent, 1200*time.Millisecond) },
		keyHeld:    rctrlHeld.Load,
		saveFailed: saveFailed,
	}
}

// runVoiceFile sends one recorded clip through the whole flow and waits
// until Axon Voice is idle again.
func runVoiceFile(j *voiceHub, wav []byte) error {
	c := newVoiceCtl(voicePortsFor(j))
	j.ctl = c
	go c.run()
	go func() { // measure the providers now and every six hours
		for {
			benchProviders(context.Background(), j.key)
			time.Sleep(benchEvery)
		}
	}()
	c.post(vevent{kind: evFile, pcm: wav})
	busy := false
	for quiet := 0; quiet < 15; time.Sleep(20 * time.Millisecond) {
		if s := c.get(); s == vIdle || s == vError {
			if busy {
				quiet++
			}
		} else {
			busy, quiet = true, 0
		}
	}
	c.post(vevent{kind: evQuit})
	return nil
}

func runVoice(j *voiceHub, foreground bool) error {
	if !foreground {
		// Run as a windowless app: start ourselves detached and return.
		exe, _ := os.Executable()
		cmd := exec.Command(exe, "voice", "-fg")
		_ = os.MkdirAll(voiceDir(), 0o700)
		if log, err := os.Create(filepath.Join(voiceDir(), "voice.log")); err == nil {
			cmd.Stdout, cmd.Stderr = log, log
		}
		detach(cmd)
		if err := cmd.Start(); err != nil {
			// Retry without CREATE_BREAKAWAY_FROM_JOB when launched from a
			// terminal/IDE job that forbids breakaway (Access is denied).
			cmd2 := exec.Command(exe, "voice", "-fg")
			cmd2.Stdout, cmd2.Stderr = cmd.Stdout, cmd.Stderr
			detachNoBreakaway(cmd2)
			if err2 := cmd2.Start(); err2 != nil {
				return err2
			}
		}
		fmt.Println("Axon Voice is on: hold Right Ctrl to talk.")
		return nil
	}
	name, _ := windows.UTF16PtrFromString("Local\\AxonVoice")
	if _, err := windows.CreateMutex(nil, false, name); err == windows.ERROR_ALREADY_EXISTS {
		return fmt.Errorf("axon voice is already running")
	}
	c := newVoiceCtl(voicePortsFor(j))
	j.ctl = c
	j.ensureBrain(openPlayer)
	hudShow, hudPending, hudSpeakLevel = hud.set, hud.addPending, c.speakLevel
	go c.run()
	go func() { // measure the providers now and every six hours
		for {
			benchProviders(context.Background(), j.key)
			time.Sleep(benchEvery)
		}
	}()

	runtime.LockOSThread()
	w := newHUD(c)
	held, chord, f23Held := false, false, false
	var lastDown time.Time
	send := func(kind int) {
		select {
		case c.ev <- vevent{kind: kind}:
		default:
		}
	}
	cb := windows.NewCallback(func(code int, wparam uintptr, k *kbdHook) uintptr {
		if code != 0 || k.Flags&0x10 != 0 { // injected keys are not the user
			rc, _, _ := nextHk.Call(0, uintptr(code), wparam, uintptr(unsafe.Pointer(k)))
			return rc
		}
		down := wparam == wmKeyDown || wparam == wmSysDown
		up := wparam == wmKeyUp || wparam == wmSysUp
		switch {
		case k.VK == vkRCtrl && down:
			rctrlHeld.Store(true)
			if !held && time.Since(lastDown) >= 150*time.Millisecond {
				held, chord = true, false
				lastDown = time.Now()
				send(evKeyDown)
			}
			return 1
		case k.VK == vkRCtrl && up:
			rctrlHeld.Store(false)
			if held && !chord {
				send(evKeyUp)
			}
			held = false
			return 1
		case k.VK == vkF23 && down:
			if !f23Held && time.Since(lastDown) >= 150*time.Millisecond {
				f23Held = true
				lastDown = time.Now()
				// A stray Win release would open Start: tap an unassigned key first.
				keybd.Call(0xE8, 0, 0, 0)
				keybd.Call(0xE8, 0, 2, 0)
				send(evToggle)
			}
			return 1
		case k.VK == vkF23 && up:
			f23Held = false
			return 1
		case k.VK == vkPlay:
			switch c.get() {
			case vPlaying, vPaused, vRecording:
				if down {
					send(evPlayPause)
				}
				return 1
			}
		case k.VK == vkStop:
			switch c.get() {
			case vGenerating, vPlaying, vPaused:
				if down {
					send(evStop)
				}
				return 1
			}
		case held && down && !chord:
			chord = true // Right Ctrl + key: a shortcut, not talk
			send(evChord)
		}
		rc, _, _ := nextHk.Call(0, uintptr(code), wparam, uintptr(unsafe.Pointer(k)))
		return rc
	})
	if h, _, err := hookEx.Call(whKeyLL, cb, 0, 0); h == 0 {
		return fmt.Errorf("keyboard hook: %v", err)
	}
	fmt.Println("Axon Voice is on. Hold Right Ctrl to talk, release to send.")
	var msg [48]byte
	for {
		if rc, _, _ := getMsg.Call(uintptr(unsafe.Pointer(&msg[0])), 0, 0, 0); int32(rc) <= 0 {
			w.trayRemove()
			c.post(vevent{kind: evQuit})
			time.Sleep(50 * time.Millisecond)
			return nil
		}
		translate.Call(uintptr(unsafe.Pointer(&msg[0])))
		dispatchMsg.Call(uintptr(unsafe.Pointer(&msg[0])))
	}
}
