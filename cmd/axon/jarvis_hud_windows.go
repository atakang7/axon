//go:build windows

package main

import (
	"math"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The HUD is a small black hole that always shows what Jarvis is really
// doing, with no text:
//
//	idle         faint, breathing slowly
//	listen       the accretion ring bends with your voice (real mic levels)
//	no signal    amber, still: the mic is giving nothing
//	transcribe   particles spiral into the hole
//	think        violet, spinning while the request is routed
//	sent         a jet fires upward to the agent
//	generate     a bright arc runs around the ring
//	speak        waves roll outward with the spoken audio
//	paused       frozen
//	error        red pulse
//	work         a small amber ember while agents are on a request

var (
	gdi32       = windows.NewLazySystemDLL("gdi32.dll")
	shell32     = windows.NewLazySystemDLL("shell32.dll")
	regClass    = user32.NewProc("RegisterClassExW")
	createWin   = user32.NewProc("CreateWindowExW")
	defProc     = user32.NewProc("DefWindowProcW")
	setTimer    = user32.NewProc("SetTimer")
	updLayered  = user32.NewProc("UpdateLayeredWindow")
	getDC       = user32.NewProc("GetDC")
	sysMetrics  = user32.NewProc("GetSystemMetrics")
	dpiAware    = user32.NewProc("SetProcessDPIAware")
	dpiSystem   = user32.NewProc("GetDpiForSystem")
	postQuit    = user32.NewProc("PostQuitMessage")
	popupMenu   = user32.NewProc("CreatePopupMenu")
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
	pending int       // requests an agent is still working on
	// the last 20 ms mic frame, raw; frames smooth it
	rms, peak float64
	bands     [6]float64
	heard     time.Time // last frame with any signal
}

var hud = &hudState{}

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
	defer h.mu.Unlock()
	if state == hudIdle {
		if h.until.After(time.Now()) {
			return // let the passing state (the jet) finish, idle follows it
		}
		state = h.rest()
	}
	if state != h.state {
		h.since = time.Now()
	}
	h.state, h.until = state, time.Time{}
	if hold > 0 {
		h.until = time.Now().Add(hold)
	}
}

func (h *hudState) addPending(d int) {
	h.mu.Lock()
	h.pending += d
	if h.state == hudWork || h.state == hudIdle {
		h.state = h.rest()
	}
	h.mu.Unlock()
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
		return [3]float64{0.62, 0.38, 1.0}
	case hudSent:
		return [3]float64{0.25, 1.0, 0.6}
	case hudWork:
		return [3]float64{1.0, 0.62, 0.2}
	case hudSpeak:
		return [3]float64{0.3, 0.62, 1.0}
	case hudError:
		return [3]float64{1.0, 0.25, 0.3}
	case hudTranscribe:
		return [3]float64{0.5, 0.55, 1.0}
	case hudGenerate:
		return [3]float64{0.35, 0.7, 1.0}
	case hudPaused:
		return [3]float64{0.45, 0.55, 0.75}
	case hudIdle:
		return [3]float64{0.6, 0.72, 1.0}
	case hudNoSignal:
		return [3]float64{1.0, 0.7, 0.25}
	}
	return [3]float64{0.15, 0.9, 1.0}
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
	skip       int
	mic        [8]float64 // smoothed rms, peak, bands
	voice      []float64  // smoothed speaker loudness per frame
	vis        float64    // drawn visibility, eases toward the state's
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

const wmTray = 0x8000 + 1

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

	name, _ := windows.UTF16PtrFromString("AxonJarvisHUD")
	wc := wndClassEx{Proc: windows.NewCallback(w.proc), ClassName: name}
	wc.Size = uint32(unsafe.Sizeof(wc))
	regClass.Call(uintptr(unsafe.Pointer(&wc)))
	// layered | topmost | toolwindow (no taskbar) | transparent (clicks pass) | noactivate
	exStyle := uintptr(0x80000 | 0x8 | 0x80 | 0x20 | 0x08000000)
	w.hwnd, _, _ = createWin.Call(exStyle, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(name)),
		0x80000000|0x10000000, uintptr(w.x), uintptr(w.y), uintptr(w.w), uintptr(w.h), 0, 0, 0, 0) // popup | visible

	screen, _, _ := getDC.Call(0)
	w.mem, _, _ = compatDC.Call(screen)
	bi := bitmapInfo{Size: 40, Width: int32(w.w), Height: -int32(w.h), Planes: 1, Bits: 32}
	var bits unsafe.Pointer
	bmp, _, _ := dibSection.Call(w.mem, uintptr(unsafe.Pointer(&bi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	selectObj.Call(w.mem, bmp)
	w.bits = unsafe.Slice((*byte)(bits), w.w*w.h*4)

	nid := notifyIconData{Wnd: w.hwnd, ID: 1, Flags: 0x1 | 0x2 | 0x4, CallbackMessage: wmTray, Icon: orbIcon()}
	nid.Size = uint32(unsafe.Sizeof(nid))
	copy(nid.Tip[:], windows.StringToUTF16("Jarvis: hold Right Ctrl to talk"))
	notifyIcon.Call(0, uintptr(unsafe.Pointer(&nid))) // NIM_ADD
	w.trayRemove = func() { notifyIcon.Call(2, uintptr(unsafe.Pointer(&nid))) }

	setTimer.Call(w.hwnd, 1, 16, 0)
	return w
}

func (w *hudWindow) proc(hwnd, msg, wparam, lparam uintptr) uintptr {
	switch msg {
	case 0x0113: // WM_TIMER
		w.frame()
		return 0
	case wmTray:
		if lparam == 0x0205 || lparam == 0x0202 { // right or left button up
			var pt [2]int32
			cursorPos.Call(uintptr(unsafe.Pointer(&pt)))
			m, _, _ := popupMenu.Call()
			for i, s := range []string{"Replay last answer", "Retry last failed", "Quit Jarvis"} {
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
	hud.mu.Unlock()
	if st == hudListen && quiet > 700*time.Millisecond {
		st, age = hudNoSignal, quiet.Seconds()-0.7
	}
	target := 1.0
	if st == hudIdle {
		target = 0.4
	}
	if st == hudIdle && math.Abs(w.vis-target) < 0.004 {
		if w.skip++; w.skip < 6 {
			return
		}
	}
	w.skip = 0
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
	sig := hudSignal{level: w.mic[0], peak: w.mic[1], voice: w.voice}
	copy(sig.bands[:], w.mic[2:])
	w.paint(w.clock, st, age, sig)
	w.push(w.vis)
}

// paint draws a small black hole: a black shadow, a thin photon ring, a
// tilted accretion disk swirling around it whose far side is lensed up over
// the top, plus what each state adds (see the top of this file).
func (w *hudWindow) paint(t float64, st int, age float64, sig hudSignal) {
	s, L := w.scale, w.cur
	c := L.col
	cx := float64(w.w)/2 + math.Sin(t*0.5)*2*s
	cy := float64(w.h) - 62*s + math.Cos(t*0.7)*2*s
	if L.shake > 0.05 {
		cx += math.Sin(t*55) * 3 * s * L.shake * math.Exp(-age*2)
	}
	listen := st == hudListen
	energy := 0.0
	if listen {
		energy = sig.level
	}
	breath := 0.04 * math.Sin(t*1.8)
	if st == hudIdle {
		breath = 0.06 * math.Sin(t*0.9)
	}
	rh := 12 * s * L.size * (1 + breath + 0.12*energy)
	glow := 0.85 + L.rings*0.35 + energy*0.9
	switch st {
	case hudError:
		glow *= 0.55 + 0.45*math.Cos(age*9)
	case hudIdle:
		glow *= 0.8 + 0.2*math.Sin(t*0.9)
	case hudPaused:
		glow *= 0.7
	}
	ph := w.phase * 2 * math.Pi
	const tilt = 0.24
	rIn, rOut := rh*1.55, rh*3.5
	jet := 0.0
	if st == hudSent {
		jet = math.Max(0, 1-age*0.9)
	}
	// speech leaves as waves: the ring at distance d shows the loudness of
	// what played when that wave left the shadow
	const waveLen, waveHz = 0.55, 2.6 // in shadow radii, per second
	waveAt := func(d float64) float64 {
		lag := (d/rh - 1.2) / (waveLen * waveHz) // seconds since it left
		i := len(sig.voice) - 1 - int(lag*60)
		if lag < 0 || i < 0 {
			return 0
		}
		return sig.voice[i]
	}
	for y := 0; y < w.h; y++ {
		fy := float64(y) + 0.5
		for x := 0; x < w.w; x++ {
			fx := float64(x) + 0.5
			dx, dy := fx-cx, fy-cy
			d := math.Hypot(dx, dy)
			var r, g, b, al float64
			add := func(k, hot float64) { // k: intensity, hot: 0 tint .. 1 white
				r += k * (c[0]*(1-hot) + hot)
				g += k * (c[1]*(1-hot) + hot)
				b += k * (c[2]*(1-hot) + hot)
			}
			if d < rOut*1.3+4*s || (jet > 0 && math.Abs(dx) < 10*s) {
				ang := math.Atan2(dy, dx)
				bend := 1.0
				if listen { // the voice's spectrum bends the ring
					var dfm float64
					for k, a := range sig.bands {
						dfm += a * 0.07 * math.Sin(float64(k+2)*ang+t*(1+0.7*float64(k)))
					}
					bend += dfm + sig.peak*0.04*math.Sin(9*ang-t*14)
				}
				q := d / (rh * bend)
				// lensed far side of the disk: an arc hugging the shadow, strong on top
				if q > 1 {
					up := -dy / (d + 1e-9)
					w8 := 0.35 + 0.65*smooth(-0.3, 0.9, up)
					tex := 0.8 + 0.2*math.Sin(3*ang+ph*1.4)
					add(w8*tex*glow*0.95*math.Exp(-math.Pow((q-1.45)/0.28, 2)), 0.25)
				}
				// photon ring
				add(glow*0.8*math.Exp(-math.Pow((q-1.04)/0.035, 2)), 0.55)
				if st == hudGenerate { // a bright arc running round the ring
					head := math.Cos(ang - t*5)
					add(glow*1.1*math.Pow(math.Max(0, head), 10)*math.Exp(-math.Pow((q-1.12)/0.07, 2)), 0.7)
				}
				if st == hudSpeak && q > 1.2 {
					if a := waveAt(d); a > 0.01 {
						wave := 0.5 + 0.5*math.Cos(2*math.Pi*((q-1.2)/waveLen-t*waveHz))
						add(a*1.3*math.Pow(wave, 3)*smooth(rOut*1.3, rOut*0.6, d), 0.3)
					}
				}
				// near side of the disk, flattened by the tilt
				u, v := dx, dy/tilt
				rd := math.Hypot(u, v) / bend
				if rd > rIn*0.8 && rd < rOut*1.2 {
					inFront := dy > 0 || d > rh*1.02
					if inFront {
						prof := smooth(rIn*0.8, rIn*1.05, rd) * smooth(rOut*1.2, rOut*0.55, rd) * math.Pow(rIn/rd, 1.6)
						a := math.Atan2(v, u)
						// spiral streaks drifting with the spin, faster inside
						sp := a - ph*(rIn/rd)*1.6 + math.Log(rd/rIn)*1.3
						tex := 0.72 + 0.28*math.Sin(2*sp)
						dop := 1 + 0.55*(-u/rd) // approaching side is brighter
						k := prof * tex * dop * glow * 1.25
						add(k, smooth(rIn*2.2, rIn, rd)*0.8)
					}
				}
				// relativistic jet out of the pole
				if jet > 0 && dy < 0 {
					h := -dy
					front := (1 - age*0.9) // fades as it travels
					reach := age * 260 * s
					if h < reach {
						wid := 1.2*s + h*0.04
						k := jet * front * math.Exp(-math.Pow(dx/wid, 2)) * smooth(reach, reach-40*s, h) * smooth(rh*0.6, rh*1.4, h)
						add(k*1.6, 0.6)
					}
				}
				r, g, b = math.Min(r, 1), math.Min(g, 1), math.Min(b, 1)
				al = math.Max(r, math.Max(g, b))
				// the shadow itself: true black, opaque, soft edge
				if sh := smooth(rh*1.0, rh*0.9, d); sh > 0 && !(dy > 0 && math.Hypot(dx, dy/tilt) > rIn*0.8 && math.Hypot(dx, dy/tilt) < rOut && r+g+b > 0.05) {
					r, g, b = r*(1-sh), g*(1-sh), b*(1-sh)
					al = math.Max(al, sh)
				}
			}
			i := (y*w.w + x) * 4
			w.bits[i], w.bits[i+1], w.bits[i+2], w.bits[i+3] = uint8(b*255), uint8(g*255), uint8(r*255), uint8(al*255)
		}
	}
	// particles in the disk plane
	dot := func(rr, a, k float64) {
		px, py := cx+rr*math.Cos(a), cy+rr*math.Sin(a)*tilt
		if math.Sin(a) < 0 && math.Hypot(px-cx, py-cy) < rh*1.05 {
			return // behind the shadow
		}
		w.splat(px, py, 1.3*s, k, c)
	}
	switch st {
	case hudTranscribe: // falling in, faster and brighter as they near the shadow
		const n = 22
		for i := 0; i < n; i++ {
			f := math.Mod(t*0.55+float64(i)/n, 1)
			rr := rh * (1.05 + 2.9*math.Pow(1-f, 1.4))
			a := float64(i)*2.39996 + t*0.4 + 2.2/(rr/rh)
			dot(rr, a, 0.35+0.65*f)
		}
	case hudListen: // riding the disk, kicked outward by the voice's peaks
		const n = 16
		for i := 0; i < n; i++ {
			base := rIn * (1.1 + 1.1*math.Mod(float64(i)*0.618, 1))
			a := float64(i)*2.39996 + ph*(rIn/base)*0.5
			kick := sig.peak * 9 * s * (0.5 + 0.5*math.Sin(float64(i)*1.7+t*9))
			dot(base+kick, a, 0.25+0.6*sig.level)
		}
	}
}

// splat adds a soft dot of colour col at (x, y).
func (w *hudWindow) splat(x, y, rad, k float64, col [3]float64) {
	for py := int(y - 3*rad); py <= int(y+3*rad); py++ {
		for px := int(x - 3*rad); px <= int(x+3*rad); px++ {
			if px < 0 || py < 0 || px >= w.w || py >= w.h {
				continue
			}
			e := k * math.Exp(-(math.Pow(float64(px)+0.5-x, 2)+math.Pow(float64(py)+0.5-y, 2))/(rad*rad))
			i := (py*w.w + px) * 4
			for ch, cv := range [3]float64{col[2]*0.6 + 0.4, col[1]*0.6 + 0.4, col[0]*0.6 + 0.4} {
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
	screen, _, _ := getDC.Call(0)
	updLayered.Call(w.hwnd, screen, uintptr(unsafe.Pointer(&pos)), uintptr(unsafe.Pointer(&size)), w.mem,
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
