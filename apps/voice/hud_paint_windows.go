package voice

import (
	"math"
	"time"
	"unsafe"
)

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
		glow = 0.60 + 0.15*math.Sin(t*0.9)
	case hudError:
		glow = 0.85 + 0.15*math.Cos(age*9)
	case hudPaused, hudNoSignal:
		glow = 0.75
	}
	// Subtle obsidian glass backdrop disc with a 1px hairline border so the orb
	// stays crisp and legible over both dark and light desktops.
	w.paintBackdrop(cx, cy, r0*1.28, s, st, col)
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

// paintBackdrop draws a translucent obsidian disc (#0a0a0a) with a subtle 1px
// hairline rim so the particle orb reads cleanly on both light and dark desktops.
func (w *hudWindow) paintBackdrop(cx, cy, rad, s float64, st int, col [3]float64) {
	pad := 3.0 * s
	x0, x1 := max(0, int(cx-rad-pad)), min(w.w-1, int(cx+rad+pad))
	y0, y1 := max(0, int(cy-rad-pad)), min(w.h-1, int(cy+rad+pad))
	bgAlpha := 0.80
	if st == hudIdle {
		bgAlpha = 0.65
	}
	rimW := math.Max(1.0, 1.1*s)
	for py := y0; py <= y1; py++ {
		dy := (float64(py) + 0.5 - cy) / 0.96
		for px := x0; px <= x1; px++ {
			dx := float64(px) + 0.5 - cx
			d := math.Hypot(dx, dy)
			if d > rad+pad {
				continue
			}
			fill := smooth(rad+1.0*s, rad-1.0*s, d) * bgAlpha
			// 1px hairline border tinted faintly toward the active state color
			rim := math.Exp(-math.Pow((d-rad)/rimW, 2)) * 0.45
			a := math.Min(1, fill+rim)
			if a < 0.004 {
				continue
			}
			// premultiplied obsidian #0a0a0a + subtle hairline tint
			r := (0.04*fill + (0.22+0.25*col[0])*rim)
			g := (0.04*fill + (0.22+0.25*col[1])*rim)
			b := (0.045*fill + (0.24+0.25*col[2])*rim)
			i := (py*w.w + px) * 4
			w.bits[i] = uint8(math.Min(255, b*255))
			w.bits[i+1] = uint8(math.Min(255, g*255))
			w.bits[i+2] = uint8(math.Min(255, r*255))
			w.bits[i+3] = uint8(math.Min(255, a*255))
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
