package voice

import (
	"fmt"
	"runtime"
	"sync/atomic"
	"unsafe"

	"golang.org/x/sys/windows"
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

func talkKeyHeld() bool { return rctrlHeld.Load() }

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
