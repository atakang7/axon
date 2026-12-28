//go:build windows

package main

import (
	"fmt"
	"runtime"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	unhookEx     = user32.NewProc("UnhookWindowsHookEx")
	peekMsg      = user32.NewProc("PeekMessageW")
	inputDesk    = user32.NewProc("OpenInputDesktop")
	closeDesk    = user32.NewProc("CloseDesktop")
	kernel32     = windows.NewLazySystemDLL("kernel32.dll")
	thisThread   = kernel32.NewProc("GetCurrentThread")
	threadWeight = kernel32.NewProc("SetThreadPriority")
)

// talkKeys turns what the keyboard does into what the voice should do. It
// takes no time and touches nothing else: every key on the computer waits for it.
type talkKeys struct {
	taken         map[uint32]bool // the keys that went down for the voice alone
	talk, copilot heldKey
	chord         bool
	pressed       uint32 // when a talk key last went down
	any           bool   // one ever did
}

type heldKey struct {
	down bool
	seen uint32 // the last time the keyboard said so
}

// lostRelease is longer than any keyboard waits before it repeats a held key.
// A key that goes down again after more than that had been let go unseen, as
// when Windows asks for permission or locks the screen.
const lostRelease = 2500 // ms

// goesDown reports whether this is a new press and not a held key repeating.
func (h *heldKey) goesDown(ms uint32) bool {
	fresh := !h.down || ms-h.seen > lostRelease
	h.seen = ms
	return fresh
}

// bounces reports whether a talk key went down only just before.
func (k *talkKeys) bounces(ms uint32) bool {
	if k.any && ms-k.pressed < 150 {
		return true
	}
	k.pressed, k.any = ms, true
	return false
}

const noEvent = -1

// see handles one key at ms, on the keyboard's own clock. mine: nobody else
// gets it. event is what to tell the voice, or noEvent. Whoever got a key going
// down also gets it coming up, or the key would stay held down for them.
func (k *talkKeys) see(vk, ms uint32, down bool, state vstate) (mine bool, event int) {
	mine, event = k.means(vk, ms, down, state)
	if k.taken == nil {
		k.taken = map[uint32]bool{}
	}
	if !down {
		mine = k.taken[vk]
		delete(k.taken, vk)
	} else if mine {
		k.taken[vk] = true
	}
	return mine, event
}

func (k *talkKeys) means(vk, ms uint32, down bool, state vstate) (mine bool, event int) {
	switch {
	case vk == vkRCtrl && down:
		if k.talk.goesDown(ms) {
			if k.talk.down = !k.bounces(ms); k.talk.down {
				k.chord = false
				return true, evKeyDown
			}
		}
		return true, noEvent
	case vk == vkRCtrl:
		said := k.talk.down && !k.chord
		k.talk.down = false
		if said {
			return true, evKeyUp
		}
		return true, noEvent
	case vk == vkF23 && down:
		if k.copilot.goesDown(ms) {
			if k.copilot.down = !k.bounces(ms); k.copilot.down {
				return true, evToggle
			}
		}
		return true, noEvent
	case vk == vkF23:
		k.copilot.down = false
		return true, noEvent
	case vk == vkPlay:
		switch state {
		case vPlaying, vPaused, vRecording:
			if down {
				return true, evPlayPause
			}
			return true, noEvent
		}
	case vk == vkStop:
		switch state {
		case vTranscribing, vRouting, vGenerating, vPlaying, vPaused:
			if down {
				return true, evStop
			}
			return true, noEvent
		}
	case k.talk.down && down && !k.chord && ms-k.talk.seen <= lostRelease:
		k.chord = true // Right Ctrl + key: a shortcut, not talk
		return false, evChord
	}
	return false, noEvent
}

// talkKeyHeld reports whether the talk key is down. While Windows shows its own
// screen (a permission question, the lock) nobody hears it being let go.
func talkKeyHeld() bool { return rctrlHeld.Load() && deskIsOurs() }

func deskIsOurs() bool {
	h, _, _ := inputDesk.Call(0, 0, 1) // DESKTOP_READOBJECTS
	if h == 0 {
		return false
	}
	closeDesk.Call(h)
	return true
}

// hookAgain is how often the keyboard is asked for anew. Windows drops a
// listener it once found too slow, and tells nobody.
var hookAgain = 30 * time.Second

// hearInjected lets a test press keys.
var hearInjected atomic.Bool

// listenToKeys hears the keyboard on a thread that does nothing else, so
// neither the overlay nor the tray menu can hold up what the user types.
func listenToKeys(state func() vstate, tell func(event int)) (stop func(), err error) {
	ready := make(chan error, 1)
	gone := make(chan struct{})
	var thread uint32
	go func() {
		defer close(gone)
		runtime.LockOSThread() // never unlocked: the thread ends with its changed priority
		self, _, _ := thisThread.Call()
		threadWeight.Call(self, 2) // highest
		thread = windows.GetCurrentThreadId()
		var msg [48]byte
		// Its address is taken anew each time: Go may move it in between.
		peekMsg.Call(uintptr(unsafe.Pointer(&msg[0])), 0, 0, 0, 0) // from here on the thread can be sent messages

		var keys talkKeys
		cb := windows.NewCallback(func(code int, wparam uintptr, k *kbdHook) uintptr {
			if code == 0 && (k.Flags&0x10 == 0 || hearInjected.Load()) && k.VK != 0xE8 { // injected keys are not the user
				down := wparam == wmKeyDown || wparam == wmSysDown
				if k.VK == vkRCtrl {
					rctrlHeld.Store(down)
				}
				mine, event := keys.see(k.VK, k.Time, down, state())
				if event == evToggle {
					// A stray Win release would open Start: tap an unassigned key
					// first. Not from in here, where it would wait for ourselves.
					go func() {
						keybd.Call(0xE8, 0, 0, 0)
						keybd.Call(0xE8, 0, 2, 0)
					}()
				}
				if event != noEvent {
					tell(event)
				}
				if mine {
					return 1
				}
			}
			rc, _, _ := nextHk.Call(0, uintptr(code), wparam, uintptr(unsafe.Pointer(k)))
			return rc
		})
		var last uintptr // the listener before this one
		hook, _, err := hookEx.Call(whKeyLL, cb, 0, 0)
		if hook == 0 {
			ready <- fmt.Errorf("keyboard hook: %v", err)
			return
		}
		setTimer.Call(0, 0, uintptr(hookAgain.Milliseconds()), 0)
		ready <- nil
		for {
			if rc, _, _ := getMsg.Call(uintptr(unsafe.Pointer(&msg[0])), 0, 0, 0); int32(rc) <= 0 {
				unhookEx.Call(hook)
				unhookEx.Call(last)
				rctrlHeld.Store(false)
				return
			}
			if *(*uint32)(unsafe.Pointer(&msg[8])) == wmTimer {
				// The one before stays until the next time: a key on its way to
				// a listener that ends just then would be heard by nobody.
				if newer, _, _ := hookEx.Call(whKeyLL, cb, 0, 0); newer != 0 {
					unhookEx.Call(last)
					last, hook = hook, newer
				}
			}
		}
	}()
	if err := <-ready; err != nil {
		return nil, err
	}
	return func() {
		postThread.Call(uintptr(thread), wmQuit, 0, 0)
		<-gone
	}, nil
}
