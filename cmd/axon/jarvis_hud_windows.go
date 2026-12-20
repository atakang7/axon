//go:build windows

package main

import (
	"image"
	"image/color"
	"math"
	"os"
	"sync"
	"time"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
	"golang.org/x/sys/windows"
)

// The HUD: a glass pill near the bottom of the screen with a living orb,
// drawn per pixel into a layered window, plus a tray icon to quit.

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
	mu          sync.Mutex
	state       int
	text, sub   string
	until       time.Time // a passing state hides itself then
	level       float64   // mic level 0..1
	vis         float64   // drawn visibility, eases toward shown/hidden
	quitRequest bool
}

var hud = &hudState{}

func (h *hudState) set(state int, text, sub string, hold time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.state, h.text, h.sub = state, text, sub
	h.until = time.Time{}
	if hold > 0 {
		h.until = time.Now().Add(hold)
	}
}

func (h *hudState) setLevel(v float64) {
	h.mu.Lock()
	h.level = h.level*0.6 + v*0.4
	h.mu.Unlock()
}

func stateColor(s int) [3]float64 {
	switch s {
	case hudThink:
		return [3]float64{0.62, 0.42, 1.0}
	case hudSent:
		return [3]float64{0.3, 1.0, 0.62}
	case hudSpeak:
		return [3]float64{0.35, 0.72, 1.0}
	case hudError:
		return [3]float64{1.0, 0.32, 0.38}
	}
	return [3]float64{0.2, 0.92, 1.0}
}

type hudWindow struct {
	hwnd, mem  uintptr
	bits       []byte
	img        *image.RGBA
	w, h       int
	x, y       int32
	scale      float64
	big, small font.Face
	start      time.Time
	col        [3]float64 // eased colour
	trayRemove func()
}

func loadFace(size float64) font.Face {
	for _, f := range []string{`C:\Windows\Fonts\bahnschrift.ttf`, `C:\Windows\Fonts\segoeui.ttf`} {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		ft, err := opentype.Parse(data)
		if err != nil {
			continue
		}
		if face, err := opentype.NewFace(ft, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingFull}); err == nil {
			return face
		}
	}
	return basicfont.Face7x13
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
func newHUD() *hudWindow {
	dpiAware.Call()
	scale := 1.0
	if d, _, _ := dpiSystem.Call(); d > 0 {
		scale = float64(d) / 96
	}
	w := &hudWindow{scale: scale, start: time.Now(), col: stateColor(hudListen)}
	w.w, w.h = int(580*scale), int(132*scale)
	sw, _, _ := sysMetrics.Call(0)
	sh, _, _ := sysMetrics.Call(1)
	w.x, w.y = int32((int(sw)-w.w)/2), int32(int(sh)-w.h-int(96*scale))
	w.big, w.small = loadFace(23*scale), loadFace(15*scale)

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
	w.img = image.NewRGBA(image.Rect(0, 0, w.w, w.h))

	nid := notifyIconData{Wnd: w.hwnd, ID: 1, Flags: 0x1 | 0x2 | 0x4, CallbackMessage: wmTray, Icon: orbIcon()}
	nid.Size = uint32(unsafe.Sizeof(nid))
	copy(nid.Tip[:], windows.StringToUTF16("Jarvis: Copilot key to talk"))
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
			label, _ := windows.UTF16PtrFromString("Quit Jarvis")
			appendMenu.Call(m, 0, 1, uintptr(unsafe.Pointer(label)))
			foreground.Call(hwnd)
			if id, _, _ := trackMenu.Call(m, 0x100|0x2, uintptr(pt[0]), uintptr(pt[1]), 0, hwnd, 0); id == 1 {
				w.trayRemove()
				postQuit.Call(0)
			}
		}
		return 0
	}
	r, _, _ := defProc.Call(hwnd, msg, wparam, lparam)
	return r
}

// frame draws one frame and pushes it to the layered window.
func (w *hudWindow) frame() {
	hud.mu.Lock()
	if !hud.until.IsZero() && time.Now().After(hud.until) {
		hud.state, hud.until = hudHidden, time.Time{}
	}
	st, text, sub, level := hud.state, hud.text, hud.sub, hud.level
	target := 1.0
	if st == hudHidden {
		target = 0
	}
	hud.vis += (target - hud.vis) * 0.18
	vis := hud.vis
	hud.mu.Unlock()
	if vis < 0.01 && target == 0 {
		w.push(0)
		return
	}
	want := stateColor(st)
	for i := range w.col {
		w.col[i] += (want[i] - w.col[i]) * 0.12
	}
	t := time.Since(w.start).Seconds()
	w.paint(t, st, level)
	w.text(text, sub)
	w.push(vis)
}

func smooth(e0, e1, x float64) float64 {
	t := math.Max(0, math.Min(1, (x-e0)/(e1-e0)))
	return t * t * (3 - 2*t)
}

func (w *hudWindow) paint(t float64, st int, level float64) {
	s, W, H := w.scale, float64(w.w), float64(w.h)
	c := w.col
	cx, cy := H/2, H/2
	speed, arc := 0.22, 0.32
	pulse := 0.06 * math.Sin(t*3.1)
	switch st {
	case hudThink:
		speed, arc, pulse = 0.9, 0.22, 0.04*math.Sin(t*9)
	case hudSpeak:
		pulse = 0.1 * math.Abs(math.Sin(t*7.3)) * (0.6 + 0.4*math.Sin(t*2.3))
	}
	r0 := 26 * s * (1 + pulse + 0.45*level)
	rad := H / 2
	pix := w.img.Pix
	for y := 0; y < w.h; y++ {
		fy := float64(y) + 0.5
		for x := 0; x < w.w; x++ {
			fx := float64(x) + 0.5
			// pill signed distance
			px := math.Max(math.Abs(fx-W/2)-(W/2-rad), 0)
			sd := math.Hypot(px, fy-H/2) - (rad - 1.5*s)
			cov := math.Max(0, math.Min(1, 0.5-sd))
			// glass: dark, faint vertical sheen, scanlines
			sheen := 0.035 * (1 - fy/H)
			scan := 0.012 * math.Sin(fy*1.6/s)
			r, g, b := 0.02+sheen+scan, 0.035+sheen+scan, 0.06+sheen+scan
			a := 0.82
			// rim glow
			rim := math.Exp(-(sd*sd)/(2.2*s*s)) * 0.75
			r, g, b = r+c[0]*rim, g+c[1]*rim, b+c[2]*rim
			a = math.Max(a, rim)
			// orb
			dx, dy := fx-cx, fy-cy
			d := math.Hypot(dx, dy)
			if d < r0+40*s {
				core := smooth(r0, 0, d)
				halo := math.Exp(-math.Pow((d-r0)/(9*s), 2)) * 0.9
				white := math.Pow(core, 5) * 0.9
				in := math.Pow(core, 1.4)*1.3 + halo
				// rotating arcs
				ang := math.Atan2(dy, dx)/(2*math.Pi) + 0.5
				r1, r2 := r0+13*s, r0+21*s
				if f := math.Mod(ang-t*speed+10, 1); f < arc {
					in += math.Exp(-math.Pow((d-r1)/(1.3*s), 2)) * smooth(0, 0.06, f) * smooth(arc, arc-0.06, f)
				}
				if f := math.Mod(ang+t*speed*1.7+10, 1); f < arc*0.55 {
					in += 0.55 * math.Exp(-math.Pow((d-r2)/(1.1*s), 2))
				}
				// tick ring
				if math.Mod(ang*48, 1) < 0.18 {
					in += 0.25 * math.Exp(-math.Pow((d-(r2+8*s))/(1.2*s), 2))
				}
				r, g, b = r+c[0]*in+white, g+c[1]*in+white, b+c[2]*in+white
			}
			a *= cov
			r, g, b = math.Min(r, 1)*cov, math.Min(g, 1)*cov, math.Min(b, 1)*cov
			i := y*w.img.Stride + x*4
			pix[i], pix[i+1], pix[i+2], pix[i+3] = uint8(r*255), uint8(g*255), uint8(b*255), uint8(a*255)
		}
	}
	if st == hudListen || st == hudSpeak {
		w.bars(t, level)
	}
}

// bars draws a small live waveform at the pill's right end.
func (w *hudWindow) bars(t, level float64) {
	s := w.scale
	n, bw, gap := 9, int(3*s), int(4*s)
	x0 := w.w - int(H2(w)) - n*(bw+gap)
	for i := 0; i < n; i++ {
		amp := 0.15 + 0.85*math.Abs(math.Sin(t*6+float64(i)*0.9))*math.Min(1, 0.25+level*2)
		hgt := int(amp * 30 * s)
		x := x0 + i*(bw+gap)
		for y := w.h/2 - hgt/2; y < w.h/2+hgt/2; y++ {
			for xx := x; xx < x+bw; xx++ {
				j := y*w.img.Stride + xx*4
				w.img.Pix[j] = uint8(math.Min(255, float64(w.img.Pix[j])+w.col[0]*200))
				w.img.Pix[j+1] = uint8(math.Min(255, float64(w.img.Pix[j+1])+w.col[1]*200))
				w.img.Pix[j+2] = uint8(math.Min(255, float64(w.img.Pix[j+2])+w.col[2]*200))
			}
		}
	}
}

func H2(w *hudWindow) float64 { return float64(w.h) * 0.42 }

func fit(face font.Face, s string, max fixed.Int26_6) string {
	if font.MeasureString(face, s) <= max {
		return s
	}
	for len(s) > 0 && font.MeasureString(face, s+"Ã¢â‚¬Â¦") > max {
		_, n := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-n]
	}
	return s + "Ã¢â‚¬Â¦"
}

func (w *hudWindow) text(text, sub string) {
	s := w.scale
	x := int(float64(w.h) + 6*s)
	max := fixed.I(w.w - x - int(H2(w)) - int(80*s))
	if sub == "" {
		d := font.Drawer{Dst: w.img, Src: image.NewUniform(color.RGBA{235, 245, 255, 255}), Face: w.big,
			Dot: fixed.P(x, w.h/2+int(8*s))}
		d.DrawString(fit(w.big, text, max))
		return
	}
	d := font.Drawer{Dst: w.img, Src: image.NewUniform(color.RGBA{235, 245, 255, 255}), Face: w.big,
		Dot: fixed.P(x, w.h/2-int(2*s))}
	d.DrawString(fit(w.big, text, max))
	col := color.RGBA{uint8(w.col[0] * 255), uint8(w.col[1] * 255), uint8(w.col[2] * 255), 255}
	d = font.Drawer{Dst: w.img, Src: image.NewUniform(col), Face: w.small, Dot: fixed.P(x, w.h/2+int(22*s))}
	d.DrawString(fit(w.small, sub, max))
}

// push copies the RGBA frame (premultiplied) into the BGRA DIB and shows it.
func (w *hudWindow) push(vis float64) {
	src := w.img.Pix
	for i := 0; i < len(src); i += 4 {
		w.bits[i], w.bits[i+1], w.bits[i+2], w.bits[i+3] = src[i+2], src[i+1], src[i], src[i+3]
	}
	pos := [2]int32{w.x, w.y}
	size := [2]int32{int32(w.w), int32(w.h)}
	zero := [2]int32{}
	blend := uint32(0) | uint32(uint8(vis*255))<<16 | 1<<24 // AC_SRC_OVER, alpha, AC_SRC_ALPHA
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
