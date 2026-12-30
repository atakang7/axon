//go:build windows

package voice

import (
	"encoding/binary"
	"errors"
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

	"github.com/atakang7/axon/v2/internal/proctree"
	"github.com/atakang7/axon/v2/voice/audio"
	"golang.org/x/sys/windows"
)

var (
	user32       = windows.NewLazySystemDLL("user32.dll")
	winmm        = windows.NewLazySystemDLL("winmm.dll")
	kernel32     = windows.NewLazySystemDLL("kernel32.dll")
	hookEx       = user32.NewProc("SetWindowsHookExW")
	unhookEx     = user32.NewProc("UnhookWindowsHookEx")
	nextHk       = user32.NewProc("CallNextHookEx")
	getMsg       = user32.NewProc("GetMessageW")
	peekMsg      = user32.NewProc("PeekMessageW")
	postThread   = user32.NewProc("PostThreadMessageW")
	keybd        = user32.NewProc("keybd_event")
	keyState     = user32.NewProc("GetAsyncKeyState")
	getCurThread = kernel32.NewProc("GetCurrentThread")
	getCurTID    = kernel32.NewProc("GetCurrentThreadId")
	setPriority  = kernel32.NewProc("SetThreadPriority")
	inOpen       = winmm.NewProc("waveInOpen")
	inCount      = winmm.NewProc("waveInGetNumDevs")
	inMsg        = winmm.NewProc("waveInMessage")
	inPrep       = winmm.NewProc("waveInPrepareHeader")
	inUnpr       = winmm.NewProc("waveInUnprepareHeader")
	inAdd        = winmm.NewProc("waveInAddBuffer")
	inStart      = winmm.NewProc("waveInStart")
	inStop       = winmm.NewProc("waveInStop")
	inReset      = winmm.NewProc("waveInReset")
	inClose      = winmm.NewProc("waveInClose")
	outOpen      = winmm.NewProc("waveOutOpen")
	outPrep      = winmm.NewProc("waveOutPrepareHeader")
	outUnpr      = winmm.NewProc("waveOutUnprepareHeader")
	outWrite     = winmm.NewProc("waveOutWrite")
	outPause     = winmm.NewProc("waveOutPause")
	outResume    = winmm.NewProc("waveOutRestart")
	outReset     = winmm.NewProc("waveOutReset")
	outClose     = winmm.NewProc("waveOutClose")
	outPos       = winmm.NewProc("waveOutGetPosition")
	playSnd      = winmm.NewProc("PlaySoundW")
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
	paused  bool
	stopped bool
	fin     chan struct{}
}

// playHead notices a speaker that went away: sound is waiting, nobody paused
// it, and the position has not moved for a while. Windows never says so.
type playHead struct {
	at    uint32
	moved time.Time
}

func (h *playHead) stuck(now time.Time, at uint32, waiting, paused bool) bool {
	if at != h.at || !waiting || paused || h.moved.IsZero() {
		h.at, h.moved = at, now
		return false
	}
	return now.Sub(h.moved) > 2*time.Second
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
	if rc, _, _ := outWrite.Call(p.h, uintptr(unsafe.Pointer(h)), hdrSize); rc != 0 {
		h.Flags |= 1 // refused: it will never play, so nobody waits for it
	}
}

func (p *wavePlayer) end() { p.mu.Lock(); p.ended = true; p.mu.Unlock() }
func (p *wavePlayer) pause() {
	p.mu.Lock()
	p.paused = true
	outPause.Call(p.h)
	p.mu.Unlock()
}
func (p *wavePlayer) resume() {
	p.mu.Lock()
	p.paused = false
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
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped {
		return 0
	}
	at := int(p.position()) &^ 1
	win := p.rate * 2 / 50
	if at >= len(p.all) {
		return 0
	}
	return math.Min(1, audio.RMS(p.all[at:min(len(p.all), at+win)])*4)
}

// position is how many bytes have been heard. The caller holds p.mu.
func (p *wavePlayer) position() uint32 {
	mt := [3]uint32{4} // TIME_BYTES
	outPos.Call(p.h, uintptr(unsafe.Pointer(&mt[0])), unsafe.Sizeof(mt))
	return mt[1]
}

// watch closes fin once everything written has played (or on stop) and frees the device.
func (p *wavePlayer) watch() {
	var head playHead
	for {
		time.Sleep(10 * time.Millisecond)
		p.mu.Lock()
		waiting := false
		for _, h := range p.hdrs {
			if h.Flags&1 == 0 {
				waiting = true
				break
			}
		}
		over := p.stopped || p.ended && !waiting || head.stuck(time.Now(), p.position(), waiting, p.paused)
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

func talkKeyHeld() bool { return rctrlHeld.Load() }

func sendVoiceSignal(string) error {
	return errors.New("on Windows, hold Right Ctrl to talk; the media keys pause and stop")
}

func playCue(kind int) {
	playSnd.Call(uintptr(unsafe.Pointer(&cues[kind][0])), 0, 0x0001|0x0004) // SND_ASYNC | SND_MEMORY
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
		proctree.Detach(cmd)
		if err := cmd.Start(); err != nil {
			// Retry without CREATE_BREAKAWAY_FROM_JOB when launched from a
			// terminal/IDE job that forbids breakaway (Access is denied).
			cmd2 := exec.Command(exe, "voice", "-fg")
			cmd2.Stdout, cmd2.Stderr = cmd.Stdout, cmd.Stderr
			proctree.DetachNoBreakaway(cmd2)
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
	hudShow, hudWorking, hudSpeakLevel = hud.set, hud.setWorking, c.speakLevel
	go c.run()
	go keepBenching(j)

	// Isolate WH_KEYBOARD_LL on its own real-time OS thread with zero windows,
	// timers, or GDI/DWM calls so HUD drawing or tray menus can never stall
	// global Windows keyboard input.
	stopHook, err := startKeyboardHook(c)
	if err != nil {
		return err
	}
	defer stopHook()

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	w := newHUD(c)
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

// startKeyboardHook installs WH_KEYBOARD_LL on a dedicated high-priority thread
// that does nothing except pump low-level key events in microseconds.
func startKeyboardHook(c *voiceCtl) (func(), error) {
	ready := make(chan error, 1)
	var hookTID atomic.Uint32

	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		th, _, _ := getCurThread.Call()
		setPriority.Call(th, 2) // THREAD_PRIORITY_HIGHEST
		tid, _, _ := getCurTID.Call()
		hookTID.Store(uint32(tid))

		var initMsg [48]byte
		peekMsg.Call(uintptr(unsafe.Pointer(&initMsg[0])), 0, 0, 0, 0)

		held, chord, f23Held := false, false, false
		var lastDownMS uint32
		hasLastDown := false
		debounced := func(ms uint32) bool {
			if !hasLastDown || ms-lastDownMS >= 150 {
				lastDownMS, hasLastDown = ms, true
				return true
			}
			return false
		}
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
				if !held && debounced(k.Time) {
					held, chord = true, false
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
				if !f23Held && debounced(k.Time) {
					f23Held = true
					// Tap an unassigned key off the hook callback so a stray Win
					// release does not open Start without stalling WH_KEYBOARD_LL.
					go func() {
						keybd.Call(0xE8, 0, 0, 0)
						keybd.Call(0xE8, 0, 2, 0)
					}()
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

		h, _, err := hookEx.Call(whKeyLL, cb, 0, 0)
		if h == 0 {
			ready <- fmt.Errorf("keyboard hook: %v", err)
			return
		}
		defer unhookEx.Call(h)
		ready <- nil

		var msg [48]byte
		for {
			if rc, _, _ := getMsg.Call(uintptr(unsafe.Pointer(&msg[0])), 0, 0, 0); int32(rc) <= 0 {
				runtime.KeepAlive(cb)
				return
			}
			translate.Call(uintptr(unsafe.Pointer(&msg[0])))
			dispatchMsg.Call(uintptr(unsafe.Pointer(&msg[0])))
		}
	}()

	if err := <-ready; err != nil {
		return nil, err
	}
	return func() {
		if tid := hookTID.Load(); tid != 0 {
			postThread.Call(uintptr(tid), 0x0012, 0, 0) // WM_QUIT
		}
	}, nil
}
