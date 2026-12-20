//go:build windows

package main

import (
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32  = windows.NewLazySystemDLL("user32.dll")
	winmm   = windows.NewLazySystemDLL("winmm.dll")
	kernel  = windows.NewLazySystemDLL("kernel32.dll")
	hookEx  = user32.NewProc("SetWindowsHookExW")
	nextHk  = user32.NewProc("CallNextHookEx")
	getMsg  = user32.NewProc("GetMessageW")
	keybd   = user32.NewProc("keybd_event")
	inOpen  = winmm.NewProc("waveInOpen")
	inPrep  = winmm.NewProc("waveInPrepareHeader")
	inUnpr  = winmm.NewProc("waveInUnprepareHeader")
	inAdd   = winmm.NewProc("waveInAddBuffer")
	inStart = winmm.NewProc("waveInStart")
	inStop  = winmm.NewProc("waveInStop")
	inReset = winmm.NewProc("waveInReset")
	inClose = winmm.NewProc("waveInClose")
	playSnd = winmm.NewProc("PlaySoundW")
	beepK   = kernel.NewProc("Beep")
)

const (
	vkF23     = 0x86 // the Copilot key sends Win+Shift+F23
	whKeyLL   = 13
	wmKeyDown = 0x100
	wmSysDown = 0x104
)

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

// recorder captures 16 kHz mono from the default microphone.
type recorder struct {
	h    uintptr
	hdrs [8]*waveHdr
	bufs [8][]byte
	mu   sync.Mutex
	pcm  []byte
	stop chan struct{}
	done chan struct{}
}

func startRecording() (*recorder, error) {
	r := &recorder{stop: make(chan struct{}), done: make(chan struct{})}
	f := waveFormat{Tag: 1, Channels: 1, Rate: jarvisRate, ByteRate: jarvisRate * 2, Align: 2, Bits: 16}
	if rc, _, _ := inOpen.Call(uintptr(unsafe.Pointer(&r.h)), 0xFFFFFFFF, uintptr(unsafe.Pointer(&f)), 0, 0, 0); rc != 0 {
		return nil, fmt.Errorf("waveInOpen failed (%d): no microphone?", rc)
	}
	size := unsafe.Sizeof(waveHdr{})
	for i := range r.hdrs {
		r.bufs[i] = make([]byte, jarvisRate*2/10) // 100 ms
		r.hdrs[i] = &waveHdr{Data: uintptr(unsafe.Pointer(&r.bufs[i][0])), Len: uint32(len(r.bufs[i]))}
		inPrep.Call(r.h, uintptr(unsafe.Pointer(r.hdrs[i])), size)
		inAdd.Call(r.h, uintptr(unsafe.Pointer(r.hdrs[i])), size)
	}
	inStart.Call(r.h)
	go func() {
		defer close(r.done)
		next := 0
		for {
			h := r.hdrs[next]
			if h.Flags&1 != 0 { // WHDR_DONE
				chunk := r.bufs[next][:h.Recorded]
				r.pcm = append(r.pcm, chunk...)
				var sum float64
				for i := 0; i+1 < len(chunk); i += 2 {
					v := float64(int16(binary.LittleEndian.Uint16(chunk[i:]))) / 32768
					sum += v * v
				}
				if len(chunk) > 1 {
					hud.setLevel(math.Min(1, math.Sqrt(sum/float64(len(chunk)/2))*6))
				}
				select {
				case <-r.stop:
					return
				default:
				}
				h.Flags &^= 1
				inAdd.Call(r.h, uintptr(unsafe.Pointer(h)), size)
				next = (next + 1) % len(r.hdrs)
				continue
			}
			select {
			case <-r.stop:
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
	}()
	return r, nil
}

func (r *recorder) finish() []byte {
	close(r.stop)
	<-r.done
	inStop.Call(r.h)
	inReset.Call(r.h)
	size := unsafe.Sizeof(waveHdr{})
	for _, h := range r.hdrs {
		inUnpr.Call(r.h, uintptr(unsafe.Pointer(h)), size)
	}
	inClose.Call(r.h)
	runtime.KeepAlive(r.bufs)
	return r.pcm
}

func playPCM(pcm []byte, rate int) {
	wav := wavBytes(pcm, rate)
	playSnd.Call(uintptr(unsafe.Pointer(&wav[0])), 0, 0x0004) // SND_MEMORY, sync
	runtime.KeepAlive(wav)
}

func beep(freq, ms int) { go beepK.Call(uintptr(freq), uintptr(ms)) }

func runJarvis(j *jarvis, foreground bool) error {
	if !foreground {
		// Run as a windowless app: start ourselves detached and return.
		exe, _ := os.Executable()
		cmd := exec.Command(exe, "jarvis", "-fg")
		if log, err := os.Create(filepath.Join(jarvisDir(), "jarvis.log")); err == nil {
			cmd.Stdout, cmd.Stderr = log, log
		}
		detach(cmd)
		if err := cmd.Start(); err != nil {
			return err
		}
		fmt.Println("Jarvis is on: see the orb in your tray. Copilot key to talk.")
		return nil
	}
	name, _ := windows.UTF16PtrFromString("Local\\AxonJarvis")
	if _, err := windows.CreateMutex(nil, false, name); err == windows.ERROR_ALREADY_EXISTS {
		return fmt.Errorf("jarvis is already running")
	}
	hudShow, hudPending, hudVoice = hud.set, hud.addPending, hud.setVoice
	go j.speaker(playPCM)
	toggles := make(chan struct{}, 1)
	go func() {
		var rec *recorder
		for range toggles {
			if rec == nil {
				r, err := startRecording()
				if err != nil {
					fmt.Println(err)
					hud.set(hudError, "No microphone", err.Error(), 3*time.Second)
					continue
				}
				rec = r
				beep(880, 60)
				hud.set(hudListen, "Listening", "Copilot key to send", 0)
				continue
			}
			pcm := rec.finish()
			rec = nil
			hud.setLevel(0)
			beep(660, 60)
			go j.handle(pcm)
		}
	}()

	runtime.LockOSThread()
	w := newHUD()
	cb := windows.NewCallback(func(code int, wparam uintptr, k *kbdHook) uintptr {
		if code == 0 && k.VK == vkF23 && k.Flags&0x10 == 0 { // not injected
			if wparam == wmKeyDown || wparam == wmSysDown {
				// A stray Win release would open Start: tap an unassigned key first.
				keybd.Call(0xE8, 0, 0, 0)
				keybd.Call(0xE8, 0, 2, 0)
				select {
				case toggles <- struct{}{}:
				default:
				}
			}
			return 1
		}
		rc, _, _ := nextHk.Call(0, uintptr(code), wparam, uintptr(unsafe.Pointer(k)))
		return rc
	})
	if h, _, err := hookEx.Call(whKeyLL, cb, 0, 0); h == 0 {
		return fmt.Errorf("keyboard hook: %v", err)
	}
	fmt.Println("Jarvis is on. Press the Copilot key to talk, press again to send.")
	hud.set(hudSent, "Jarvis online", "Copilot key to talk", 2500*time.Millisecond)
	var msg [48]byte
	for {
		if rc, _, _ := getMsg.Call(uintptr(unsafe.Pointer(&msg[0])), 0, 0, 0); int32(rc) <= 0 {
			w.trayRemove()
			return nil
		}
		translate.Call(uintptr(unsafe.Pointer(&msg[0])))
		dispatchMsg.Call(uintptr(unsafe.Pointer(&msg[0])))
	}
}
