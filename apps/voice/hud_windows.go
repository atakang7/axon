//go:build windows

package voice

import (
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
		return [3]float64{0.22, 0.74, 1.0} // Axon cobalt-cyan
	case hudSent:
		return [3]float64{0.68, 0.96, 1.0}
	case hudWork:
		return [3]float64{0.10, 0.58, 0.34} // calm emerald
	case hudSpeak:
		return [3]float64{0.24, 0.94, 0.56}
	case hudError:
		return [3]float64{0.96, 0.24, 0.27} // Axon --bad crimson
	case hudTranscribe:
		return [3]float64{0.24, 0.82, 0.98}
	case hudGenerate:
		return [3]float64{0.20, 0.88, 0.76}
	case hudPaused:
		return [3]float64{0.28, 0.34, 0.42}
	case hudIdle:
		return [3]float64{0.12, 0.46, 0.36}
	case hudNoSignal:
		return [3]float64{0.96, 0.62, 0.04} // Axon --warn amber
	}
	return [3]float64{0.14, 0.86, 0.45} // listen: Axon --ok emerald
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

	name, _ := windows.UTF16PtrFromString("AxonAxon VoiceHUD")
	wc := wndClassEx{Proc: windows.NewCallback(w.proc), ClassName: name}
	wc.Size = uint32(unsafe.Sizeof(wc))
	regClass.Call(uintptr(unsafe.Pointer(&wc)))
	// layered | topmost | toolwindow (no taskbar) | transparent (clicks pass) | noactivate
	exStyle := uintptr(0x80000 | 0x8 | 0x80 | 0x20 | 0x08000000)
	w.hwnd, _, _ = createWin.Call(exStyle, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(name)),
		0x80000000|0x10000000, uintptr(w.x), uintptr(w.y), uintptr(w.w), uintptr(w.h), 0, 0, 0, 0) // popup | visible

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
