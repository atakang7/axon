//go:build windows

package main

import (
	"math"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The HUD is a cloud of green dots flowing like water around a circle. It
// always shows what Axon Voice is really doing, with no text:
//
//	perfect circle   all is well
//	potato           an API call is taking long: the longer, the lumpier
//	                 and the more it yellows; snaps round when it returns,
//	                 then lumps again for the next call
//	idle             dim, breathing, slow flow
//	listen           the rim ripples with your voice (real mic bands)
//	no signal        amber, still: the mic is giving nothing
//	speak            waves run around the rim with the spoken audio
//	sent             a droplet leaves upward to the agent
//	work             small droplets orbit while agents are on a request
//	paused           frozen
//	error            deep red pulse

var (
	gdi32       = windows.NewLazySystemDLL("gdi32.dll")
	shell32     = windows.NewLazySystemDLL("shell32.dll")
	regClass    = user32.NewProc("RegisterClassExW")
	createWin   = user32.NewProc("CreateWindowExW")
	defProc     = user32.NewProc("DefWindowProcW")
	setTimer    = user32.NewProc("SetTimer")
	killTimer   = user32.NewProc("KillTimer")
	postMsg     = user32.NewProc("PostMessageW")
	updLayered  = user32.NewProc("UpdateLayeredWindow")
	sysMetrics  = user32.NewProc("GetSystemMetrics")
	dpiAware    = user32.NewProc("SetProcessDPIAware")
	dpiSystem   = user32.NewProc("GetDpiForSystem")
	postQuit    = user32.NewProc("PostQuitMessage")
	popupMenu   = user32.NewProc("CreatePopupMenu")
	destroyMenu = user32.NewProc("DestroyMenu")
	appendMenu  = user32.NewProc("AppendMenuW")
	trackMenu   = user32.NewProc("TrackPopupMenu")
	cursorPos   = user32.NewProc("GetCursorPos")
	foreground  = user32.NewProc("SetForegroundWindow")
	createIcon  = user32.NewProc("CreateIconIndirect")
	dispatchMsg = user32.NewProc("DispatchMessageW")
	translate   = user32.NewProc("TranslateMessage")
	compatDC    = gdi32.NewProc("CreateCompatibleDC")
	dibSection  = gdi32.NewProc("CreateDIBSection")
	selectObj   = gdi32.NewProc("SelectObject")
	createBmp   = gdi32.NewProc("CreateBitmap")
	notifyIcon  = shell32.NewProc("Shell_NotifyIconW")
)

type hudState struct {
	mu      sync.Mutex
	state   int
	since   time.Time
	until   time.Time // a passing state ends then
	pending int       // agents working now
	// the last 20 ms mic frame, raw; frames smooth it
	rms, peak float64
	bands     [6]float64
	heard     time.Time // last frame with any signal
}

var (
	hud         = &hudState{}
	hudWakeHwnd atomic.Uintptr
)

func wakeHUD() {
	if h := hudWakeHwnd.Load(); h != 0 {
		postMsg.Call(h, wmWakeHUD, 0, 0)
	}
}

// hudSpeakLevel is the loudness of what the speaker plays right now.
var hudSpeakLevel = func() float64 { return 0 }

// rest is the state to fall back to: an ember while agents work, else idle.
func (h *hudState) rest() int {
	if h.pending > 0 {
		return hudWork
	}
	return hudIdle
}

func (h *hudState) set(state int, hold time.Duration) {
	h.mu.Lock()
	if state == hudIdle {
		if h.until.After(time.Now()) {
			h.mu.Unlock()
			return // let the passing state (the jet) finish, idle follows it
		}
		state = h.rest()
	}
	changed := state != h.state
	if changed {
		h.since = time.Now()
	}
	h.state, h.until = state, time.Time{}
	if hold > 0 {
		h.until = time.Now().Add(hold)
	}
	h.mu.Unlock()
	if changed || hold > 0 {
		wakeHUD()
	}
}

// setWorking shows how many agents work; one more starting sends the droplet.
func (h *hudState) setWorking(n int) {
	h.mu.Lock()
	if n == h.pending {
		h.mu.Unlock()
		return
	}
	more := n > h.pending
	h.pending = n
	if h.state != hudWork && h.state != hudIdle {
		h.mu.Unlock()
		return
	}
	h.state = h.rest()
	if more {
		h.state, h.since = hudSent, time.Now()
		h.until = h.since.Add(1200 * time.Millisecond)
	}
	h.mu.Unlock()
	wakeHUD()
}

func (h *hudState) setMic(rms, peak float64, bands [6]float64) {
	h.mu.Lock()
	h.rms, h.peak, h.bands = rms, peak, bands
	if rms > 0.0015 {
		h.heard = time.Now()
	}
	h.mu.Unlock()
}

func stateColor(s int) [3]float64 {
	switch s {
	case hudThink:
		return [3]float64{0.0, 0.78, 0.6}
	case hudSent:
		return [3]float64{0.6, 1.0, 0.7}
	case hudWork:
		return [3]float64{0.08, 0.6, 0.3}
	case hudSpeak:
		return [3]float64{0.3, 1.0, 0.55}
	case hudError:
		return [3]float64{0.9, 0.08, 0.15}
	case hudTranscribe:
		return [3]float64{0.08, 0.88, 0.55}
	case hudGenerate:
		return [3]float64{0.2, 0.92, 0.42}
	case hudPaused:
		return [3]float64{0.08, 0.42, 0.28}
	case hudIdle:
		return [3]float64{0.04, 0.55, 0.25}
	case hudNoSignal:
		return [3]float64{0.9, 0.62, 0.1}
	}
	return [3]float64{0.2, 1.0, 0.45} // listen
}

// look is what a state asks of the object; frames ease toward it.
type look struct {
	col                [3]float64
	size, wobble, spin float64
	rings, sat, shake  float64
	lobes              float64
}

// hudNoSignal is listen with a silent mic; only frames decide it.
const hudNoSignal = 100

func lookOf(s int) look {
	l := look{col: stateColor(s), size: 1, wobble: 0.05, spin: 0.3, lobes: 3}
	switch s {
	case hudThink:
		l.size, l.wobble, l.spin, l.rings, l.lobes = 0.95, 0.16, 1.2, 1, 2
	case hudSent:
		l.size, l.wobble, l.spin = 0.8, 0.08, 0.6
	case hudWork:
		l.size, l.wobble, l.spin, l.sat = 0.65, 0.04, 0.12, 1
	case hudSpeak:
		l.size, l.wobble, l.spin, l.lobes = 0.95, 0.06, 0.4, 5
	case hudError:
		l.size, l.wobble, l.shake = 0.8, 0.1, 1
	case hudTranscribe:
		l.size, l.spin, l.rings = 0.95, 0.7, 0.5
	case hudGenerate:
		l.size, l.spin, l.rings = 1, 0.5, 0.4
	case hudPaused, hudNoSignal:
		l.size, l.spin = 0.9, 0
	case hudIdle:
		l.size, l.spin = 0.75, 0.06
	}
	return l
}

func mixLook(a, b look, k float64) look {
	m := func(x, y float64) float64 { return x + (y-x)*k }
	for i := range a.col {
		a.col[i] = m(a.col[i], b.col[i])
	}
	a.size, a.wobble, a.spin = m(a.size, b.size), m(a.wobble, b.wobble), m(a.spin, b.spin)
	a.rings, a.sat, a.shake, a.lobes = m(a.rings, b.rings), m(a.sat, b.sat), m(a.shake, b.shake), m(a.lobes, b.lobes)
	return a
}

type hudWindow struct {
	hwnd, mem  uintptr
	bits       []byte
	w, h       int
	x, y       int32
	scale      float64
	start      time.Time
	last       time.Time
	phase      float64 // integrated spin
	clock      float64 // animation time; stands still while paused
	cur        look
	ctl        *voiceCtl
	timerMS    uint32
	mic        [8]float64 // smoothed rms, peak, bands
	voice      []float64  // smoothed speaker loudness per frame
	vis        float64    // drawn visibility, eases toward the state's
	strain     float64    // how long the current API call is taking, 0 round … 1.4 very lumpy
	trayRemove func()
}

type wndClassEx struct {
	Size, Style                        uint32
	Proc                               uintptr
	ClsExtra, WndExtra                 int32
	Instance, Icon, Cursor, Background uintptr
	MenuName, ClassName                *uint16
	IconSm                             uintptr
}

type notifyIconData struct {
	Size                       uint32
	Wnd                        uintptr
	ID, Flags, CallbackMessage uint32
	Icon                       uintptr
	Tip                        [128]uint16
	State, StateMask           uint32
	Info                       [256]uint16
	Version                    uint32
	InfoTitle                  [64]uint16
	InfoFlags                  uint32
	GUID                       [16]byte
	BalloonIcon                uintptr
}

type bitmapInfo struct {
	Size          uint32
	Width, Height int32
	Planes, Bits  uint16
	Compression   uint32
	SizeImage     uint32
	XPels, YPels  int32
	ClrUsed       uint32
	ClrImportant  uint32
	Colors        [4]byte
}

const (
	wmTray    = 0x8000 + 1
	wmWakeHUD = 0x8000 + 2
)

// hudClass is the kind of window an overlay is, known to Windows once; the
// overlay that answers is found by its window.
var (
	hudClass = sync.OnceValue(func() *uint16 {
		name, _ := windows.UTF16PtrFromString("AxonAxon VoiceHUD")
		wc := wndClassEx{ClassName: name, Proc: windows.NewCallback(func(hwnd, msg, wparam, lparam uintptr) uintptr {
			if w, ok := hudAt.Load(hwnd); ok {
				return w.(*hudWindow).proc(hwnd, msg, wparam, lparam)
			}
			r, _, _ := defProc.Call(hwnd, msg, wparam, lparam)
			return r
		})}
		wc.Size = uint32(unsafe.Sizeof(wc))
		regClass.Call(uintptr(unsafe.Pointer(&wc)))
		return name
	})
	hudAt sync.Map // window -> *hudWindow
)

// newHUD creates the overlay window and tray icon on the calling (locked) thread.
func newHUD(c *voiceCtl) *hudWindow {
	dpiAware.Call()
	scale := 1.0
	if d, _, _ := dpiSystem.Call(); d > 0 {
		scale = float64(d) / 96
	}
	w := &hudWindow{scale: scale, start: time.Now(), last: time.Now(), cur: lookOf(hudIdle), ctl: c}
	w.w, w.h = int(150*scale), int(190*scale)
	sw, _, _ := sysMetrics.Call(0)
	sh, _, _ := sysMetrics.Call(1)
	w.x, w.y = int32((int(sw)-w.w)/2), int32(int(sh)-w.h-int(40*scale))

	name := hudClass()
	// layered | topmost | toolwindow (no taskbar) | transparent (clicks pass) | noactivate
	exStyle := uintptr(0x80000 | 0x8 | 0x80 | 0x20 | 0x08000000)
	w.hwnd, _, _ = createWin.Call(exStyle, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(name)),
		0x80000000|0x10000000, uintptr(w.x), uintptr(w.y), uintptr(w.w), uintptr(w.h), 0, 0, 0, 0) // popup | visible
	hudAt.Store(w.hwnd, w)

	w.mem, _, _ = compatDC.Call(0) // 0: like the screen
	bi := bitmapInfo{Size: 40, Width: int32(w.w), Height: -int32(w.h), Planes: 1, Bits: 32}
	var bits unsafe.Pointer
	bmp, _, _ := dibSection.Call(w.mem, uintptr(unsafe.Pointer(&bi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	selectObj.Call(w.mem, bmp)
	w.bits = unsafe.Slice((*byte)(bits), w.w*w.h*4)

	nid := notifyIconData{Wnd: w.hwnd, ID: 1, Flags: 0x1 | 0x2 | 0x4, CallbackMessage: wmTray, Icon: orbIcon()}
	nid.Size = uint32(unsafe.Sizeof(nid))
	copy(nid.Tip[:], windows.StringToUTF16("Axon Voice: hold Right Ctrl to talk"))
	notifyIcon.Call(0, uintptr(unsafe.Pointer(&nid))) // NIM_ADD
	w.trayRemove = func() { notifyIcon.Call(2, uintptr(unsafe.Pointer(&nid))) }

	hudWakeHwnd.Store(w.hwnd)
	w.setRate(16)
	return w
}

func (w *hudWindow) setRate(ms uint32) {
	if w.hwnd == 0 || w.timerMS == ms {
		return
	}
	w.timerMS = ms
	if ms == 0 {
		killTimer.Call(w.hwnd, 1)
		return
	}
	setTimer.Call(w.hwnd, 1, uintptr(ms), 0)
}

func (w *hudWindow) proc(hwnd, msg, wparam, lparam uintptr) uintptr {
	switch msg {
	case 0x0113: // WM_TIMER
		w.frame()
		return 0
	case wmWakeHUD:
		if w.timerMS == 0 {
			w.last = time.Now().Add(-16 * time.Millisecond)
		}
		w.setRate(16)
		w.frame()
		return 0
	case 0x0002: // WM_DESTROY
		hudWakeHwnd.CompareAndSwap(hwnd, 0)
		hudAt.Delete(hwnd)
	case wmTray:
		if lparam == 0x0205 || lparam == 0x0202 { // right or left button up
			var pt [2]int32
			cursorPos.Call(uintptr(unsafe.Pointer(&pt)))
			m, _, _ := popupMenu.Call()
			defer destroyMenu.Call(m)
			for i, s := range []string{"Replay last answer", "Retry last failed", "Quit Axon Voice"} {
				label, _ := windows.UTF16PtrFromString(s)
				appendMenu.Call(m, 0, uintptr(i+1), uintptr(unsafe.Pointer(label)))
			}
			foreground.Call(hwnd)
			switch id, _, _ := trackMenu.Call(m, 0x100|0x2, uintptr(pt[0]), uintptr(pt[1]), 0, hwnd, 0); id {
			case 1:
				w.ctl.post(vevent{kind: evReplay})
			case 2:
				w.ctl.post(vevent{kind: evRetry})
			case 3:
				w.trayRemove()
				postQuit.Call(0)
			}
		}
		return 0
	}
	r, _, _ := defProc.Call(hwnd, msg, wparam, lparam)
	return r
}

func smooth(e0, e1, x float64) float64 {
	t := math.Max(0, math.Min(1, (x-e0)/(e1-e0)))
	return t * t * (3 - 2*t)
}

// hudSignal is what the audio is doing this frame, smoothed (20 ms attack, 120 ms release).
type hudSignal struct {
	level, peak float64    // mic: RMS drives ring intensity, peak particle kick
	bands       [6]float64 // mic spectrum, bends the ring
	voice       []float64  // speaker loudness, newest last, one per frame
	pending     int        // agents working now
	strain      float64
}

// frame draws one frame and pushes it to the layered window: 60 per second
// while anything happens, 10 while idle.
func (w *hudWindow) frame() {
	now := time.Now()
	hud.mu.Lock()
	if !hud.until.IsZero() && now.After(hud.until) {
		hud.state, hud.until, hud.since = hud.rest(), time.Time{}, now
	}
	st, age := hud.state, now.Sub(hud.since).Seconds()
	raw := [8]float64{math.Min(1, hud.rms*6), math.Min(1, hud.peak*1.5)}
	copy(raw[2:], hud.bands[:])
	quiet := min(now.Sub(hud.heard), now.Sub(hud.since))
	pending := hud.pending
	hud.mu.Unlock()
	if st == hudListen && quiet > 700*time.Millisecond {
		st, age = hudNoSignal, quiet.Seconds()-0.7
	}
	target := 1.0
	if st == hudIdle {
		target = 0.4
	}
	dt := math.Min(0.1, now.Sub(w.last).Seconds())
	w.last = now
	ease := func(cur, to float64) float64 {
		tau := 0.12
		if to > cur {
			tau = 0.02
		}
		return cur + (to-cur)*(1-math.Exp(-dt/tau))
	}
	for i := range w.mic {
		w.mic[i] = ease(w.mic[i], raw[i])
	}
	v := 0.0
	if st == hudSpeak {
		v = hudSpeakLevel()
	}
	last := 0.0
	if n := len(w.voice); n > 0 {
		last = w.voice[n-1]
	}
	w.voice = append(w.voice, ease(last, v))
	if len(w.voice) > 150 {
		w.voice = w.voice[len(w.voice)-150:]
	}
	w.vis += (target - w.vis) * (1 - math.Exp(-dt*8))
	w.cur = mixLook(w.cur, lookOf(st), 1-math.Exp(-dt*6))
	if st != hudPaused {
		w.clock += dt
		w.phase += w.cur.spin * dt
	}
	// An API call in flight strains the circle, relative to how long that
	// call usually takes; it snaps back (120 ms) as soon as the call returns.
	strain := 0.0
	if budget, ok := map[int]float64{hudTranscribe: 2.5, hudThink: 1.5, hudGenerate: 2}[st]; ok {
		strain = math.Min(1.4, math.Max(0, (age-0.3)/budget))
	}
	if strain > w.strain {
		w.strain += (strain - w.strain) * (1 - math.Exp(-dt/0.25))
	} else {
		w.strain = ease(w.strain, strain)
	}
	sig := hudSignal{level: w.mic[0], peak: w.mic[1], voice: w.voice, pending: pending, strain: w.strain}
	copy(sig.bands[:], w.mic[2:])
	w.paint(w.clock, st, age, sig)
	w.push(w.vis)

	wantLook := lookOf(st)
	settled := math.Abs(w.vis-target) < 0.004 &&
		math.Abs(w.cur.size-wantLook.size) < 0.005 &&
		math.Abs(w.cur.col[0]-wantLook.col[0]) < 0.005 &&
		math.Abs(w.cur.col[1]-wantLook.col[1]) < 0.005 &&
		math.Abs(w.cur.col[2]-wantLook.col[2]) < 0.005 &&
		w.strain < 0.005 &&
		w.mic[0] < 0.005
	switch {
	case (st == hudIdle || st == hudPaused) && settled && pending == 0:
		w.setRate(0) // sleep completely while idle: 0 timers, 0 DWM locks, 0% CPU
	case st == hudWork && settled:
		w.setRate(100) // gentle 10 FPS orbit while background agents work
	default:
		w.setRate(16) // 60 FPS while active or easing
	}
}

// paint draws the dot cloud: layers of dots flowing around the shape, the
// outer ones faster and brighter (water shears), each with a short trail.
func (w *hudWindow) paint(t float64, st int, age float64, sig hudSignal) {
	for i := range w.bits {
		w.bits[i] = 0
	}
	s, L := w.scale, w.cur
	col := L.col
	lump := sig.strain
	for i, warn := range [3]float64{0.8, 0.85, 0.1} { // a slow call yellows
		col[i] += (warn - col[i]) * math.Min(0.6, lump*0.45)
	}
	cx := float64(w.w) / 2
	cy := float64(w.h) - 62*s
	if L.shake > 0.05 {
		cx += math.Sin(t*55) * 3 * s * L.shake * math.Exp(-age*2)
	}
	breath := 0.03 * math.Sin(t*1.6)
	if st == hudIdle {
		breath = 0.05 * math.Sin(t*0.9)
	}
	r0 := 19 * s * L.size * (1 + breath)
	listen, speak := st == hudListen, st == hudSpeak
	nv := len(sig.voice)
	voiceAt := func(back int) float64 {
		if back < nv {
			return sig.voice[nv-1-back]
		}
		return 0
	}
	// rim is the shape's radius at angle a: a circle, lumped by strain,
	// rippled by the mic bands while listening, by the voice while speaking.
	rim := func(a float64) float64 {
		r := 1.0
		if lump > 0.001 {
			r += lump * (0.2*math.Cos(2*a+0.35*t+1) + 0.13*math.Cos(3*a-0.5*t+2) + 0.07*math.Cos(5*a+0.8*t))
		}
		if listen {
			band := math.Mod(a/(2*math.Pi)*6+6, 6)
			j := int(band)
			f := band - float64(j)
			f = f * f * (3 - 2*f)
			r += 0.35*(sig.bands[j]*(1-f)+sig.bands[(j+1)%6]*f) + 0.1*sig.level
		}
		if speak {
			pos := math.Mod(a/(2*math.Pi)+1, 1)
			r += 0.3 * voiceAt(int(pos*45)) * (0.6 + 0.4*math.Sin(6*a-5*t))
		}
		if st == hudError {
			r += 0.08 * math.Sin(age*9)
		}
		return r0 * r
	}
	glow := 1.0
	switch st {
	case hudIdle:
		glow = 0.55 + 0.15*math.Sin(t*0.9)
	case hudError:
		glow = 0.6 + 0.4*math.Cos(age*9)
	case hudPaused, hudNoSignal:
		glow = 0.6
	}
	flow := 1.0
	switch st {
	case hudIdle:
		flow = 0.3
	case hudNoSignal:
		flow = 0.05
	case hudThink, hudTranscribe, hudGenerate:
		flow = 1.6
	}
	dot := func(x, y, k float64) {
		w.splat(x, y, 0.8*s, k*glow, col)
	}
	const layers = 7
	for l := 0; l < layers; l++ {
		f := 0.35 + 0.65*float64(l)/(layers-1)
		n := int(6 + 30*f)
		speed := (0.25 + 0.55*f) * flow
		bright := 0.1 + 0.8*f*f*f
		for i := 0; i < n; i++ {
			fi := float64(i)
			a := 2*math.Pi*fi/float64(n) + speed*t + float64(l)*0.9 + 0.08*math.Sin(fi*1.7+t*1.3)
			rr := f*rim(a) + 0.7*s*math.Sin(t*2.1+fi*2.3+float64(l))
			if listen && l == layers-1 {
				rr += sig.peak * 7 * s * (0.5 + 0.5*math.Sin(fi*1.7+t*9))
			}
			for k := 0; k < 3; k++ { // the dot and its trail
				b := a - float64(k)*0.06*math.Max(0.3, flow)
				rk := rr
				if k > 0 {
					rk = f*rim(b) + 0.7*s*math.Sin(t*2.1+fi*2.3+float64(l))
				}
				dot(cx+math.Cos(b)*rk, cy+math.Sin(b)*rk*0.96, bright*[3]float64{1, 0.3, 0.1}[k])
			}
		}
	}
	// agents still working: small droplets orbiting the cloud
	for d := 0; d < min(sig.pending, 4); d++ {
		a := t*0.8 + float64(d)*2*math.Pi/float64(min(sig.pending, 4))
		ox, oy := cx+math.Cos(a)*r0*1.6, cy+math.Sin(a)*r0*1.6*0.96
		for i := 0; i < 6; i++ {
			b := float64(i)*1.047 + t*2
			dot(ox+math.Cos(b)*2.2*s, oy+math.Sin(b)*2.2*s, 0.55)
		}
	}
	// sent: a droplet leaves upward to the agent
	if st == hudSent && age < 1.2 {
		y := cy - r0 - age*age*90*s
		fade := 1 - age/1.2
		for i := 0; i < 9; i++ {
			b := float64(i) * 0.698
			dot(cx+math.Cos(b)*3*s*(1+age), y+math.Sin(b)*3*s, fade)
		}
	}
}

// splat adds a soft dot of colour col at (x, y).
func (w *hudWindow) splat(x, y, rad, k float64, col [3]float64) {
	// The fall-off is the same both ways, so it is worked out once per column
	// and once per row, not for every pixel: this runs 60 times a second.
	fall := func(d float64) float64 { return math.Exp(-d * d / (rad * rad)) }
	x0, x1 := max(0, int(x-3*rad)), min(w.w-1, int(x+3*rad))
	var room [32]float64
	across := room[:0]
	for px := x0; px <= x1; px++ {
		across = append(across, fall(float64(px)+0.5-x))
	}
	least := 1 / (255 * max(col[0], col[1], col[2])) // less than this changes no pixel
	for py := max(0, int(y-3*rad)); py <= min(w.h-1, int(y+3*rad)); py++ {
		down := k * fall(float64(py)+0.5-y)
		for j, a := range across {
			e := down * a
			if e < least {
				continue
			}
			i := (py*w.w + x0 + j) * 4
			for ch, cv := range [3]float64{col[2], col[1], col[0]} {
				w.bits[i+ch] = uint8(math.Min(255, float64(w.bits[i+ch])+e*cv*255))
			}
			w.bits[i+3] = uint8(math.Min(255, math.Max(float64(w.bits[i+3]), float64(max(w.bits[i], w.bits[i+1], w.bits[i+2])))))
		}
	}
}

// push shows the frame (already premultiplied BGRA in the DIB).
func (w *hudWindow) push(vis float64) {
	pos := [2]int32{w.x, w.y}
	size := [2]int32{int32(w.w), int32(w.h)}
	zero := [2]int32{}
	blend := uint32(uint8(vis*255))<<16 | 1<<24 // AC_SRC_OVER, alpha, AC_SRC_ALPHA
	updLayered.Call(w.hwnd, 0, uintptr(unsafe.Pointer(&pos)), uintptr(unsafe.Pointer(&size)), w.mem,
		uintptr(unsafe.Pointer(&zero)), 0, uintptr(unsafe.Pointer(&blend)), 2)
}

// orbIcon renders a small glowing orb as the tray icon.
func orbIcon() uintptr {
	const n = 32
	bi := bitmapInfo{Size: 40, Width: n, Height: -n, Planes: 1, Bits: 32}
	var bits unsafe.Pointer
	color, _, _ := dibSection.Call(0, uintptr(unsafe.Pointer(&bi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	px := unsafe.Slice((*byte)(bits), n*n*4)
	c := stateColor(hudListen)
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			d := math.Hypot(float64(x)-15.5, float64(y)-15.5)
			core := smooth(9, 0, d)
			halo := math.Exp(-math.Pow((d-9)/3.5, 2)) * 0.8
			in := math.Min(1, core*1.3+halo)
			white := math.Pow(core, 4) * 0.8
			a := math.Min(1, in+white)
			i := (y*n + x) * 4
			px[i] = uint8(math.Min(1, c[2]*in+white) * 255)
			px[i+1] = uint8(math.Min(1, c[1]*in+white) * 255)
			px[i+2] = uint8(math.Min(1, c[0]*in+white) * 255)
			px[i+3] = uint8(a * 255)
		}
	}
	mask, _, _ := createBmp.Call(n, n, 1, 1, 0)
	info := struct {
		Icon         int32
		X, Y         uint32
		Mask, Colour uintptr
	}{1, 0, 0, mask, color}
	h, _, _ := createIcon.Call(uintptr(unsafe.Pointer(&info)))
	return h
}
