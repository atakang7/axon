//go:build windows

package main

import (
	"slices"
	"testing"
	"time"
)

type keyStroke struct {
	vk, ms uint32
	down   bool
	state  vstate
	mine   bool
	event  int
}

func TestWhatEachKeyMeans(t *testing.T) {
	const letter = 0x41
	idle := vstate(vIdle)
	for name, strokes := range map[string][]keyStroke{
		"hold to talk": {
			{vkRCtrl, 1000, true, idle, true, evKeyDown},
			{vkRCtrl, 1500, true, vRecording, true, noEvent}, // repeats
			{vkRCtrl, 1530, true, vRecording, true, noEvent},
			{vkRCtrl, 9000, false, vRecording, true, evKeyUp},
		},
		"a shortcut is not talk": {
			{vkRCtrl, 1000, true, idle, true, evKeyDown},
			{letter, 1200, true, vRecording, false, evChord},
			{letter, 1300, false, vRecording, false, noEvent},
			{vkRCtrl, 1400, false, idle, true, noEvent},
			{letter, 1500, true, idle, false, noEvent},
		},
		"a worn switch presses twice": {
			{vkRCtrl, 1000, true, idle, true, evKeyDown},
			{vkRCtrl, 1040, false, vRecording, true, evKeyUp},
			{vkRCtrl, 1060, true, idle, true, noEvent},
			{vkRCtrl, 1090, false, idle, true, noEvent},
			{vkRCtrl, 2000, true, idle, true, evKeyDown},
		},
		"let go behind a permission question": {
			{vkRCtrl, 1000, true, idle, true, evKeyDown},
			{letter, 60000, true, idle, false, noEvent}, // plain typing afterwards
			{vkRCtrl, 61000, true, idle, true, evKeyDown},
			{vkRCtrl, 62000, false, vRecording, true, evKeyUp},
		},
		"a press nobody heard is let go for whoever got it": {
			{vkRCtrl, 1000, false, idle, false, noEvent},
			{vkF23, 1100, false, idle, false, noEvent},
			{vkPlay, 1200, true, idle, false, noEvent},
			{vkPlay, 1300, false, vPlaying, false, noEvent},
		},
		"the first press after the computer starts": {
			{vkRCtrl, 20, true, idle, true, evKeyDown},
		},
		"the clock wraps after 49 days": {
			{vkRCtrl, 0xFFFFFF00, true, idle, true, evKeyDown},
			{vkRCtrl, 0x100, true, vRecording, true, noEvent},
			{vkRCtrl, 0x200, false, vRecording, true, evKeyUp},
		},
		"the Copilot key": {
			{vkF23, 1000, true, idle, true, evToggle},
			{vkF23, 1500, true, vRecording, true, noEvent},
			{vkF23, 1600, false, vRecording, true, noEvent},
			{vkF23, 5000, true, vRecording, true, evToggle},
		},
		"media keys are ours only while there is something to stop": {
			{vkPlay, 1000, true, idle, false, noEvent},
			{vkStop, 1100, true, idle, false, noEvent},
			{vkPlay, 1200, true, vPlaying, true, evPlayPause},
			{vkPlay, 1300, false, vPaused, true, noEvent},
			{vkStop, 1400, true, vTranscribing, true, evStop},
			{vkStop, 1500, true, vRouting, true, evStop},
		},
	} {
		var k talkKeys
		for i, s := range strokes {
			if mine, event := k.see(s.vk, s.ms, s.down, s.state); mine != s.mine || event != s.event {
				t.Errorf("%s, stroke %d: mine %v event %d, want %v %d", name, i+1, mine, event, s.mine, s.event)
			}
		}
	}
}

// Real key presses through Windows, while the listener is renewed all the time.
// The voice takes these keys, so no other program sees them.
func TestRealKeysAreHeardOnceEach(t *testing.T) {
	hearInjected.Store(true)
	old := hookAgain
	hookAgain = 10 * time.Millisecond
	t.Cleanup(func() { hearInjected.Store(false); hookAgain = old })
	heard := make(chan int, 64)
	stop, err := listenToKeys(func() vstate { return vIdle }, func(e int) { heard <- e })
	if err != nil {
		t.Skip("no desktop here: ", err)
	}
	stopped := false
	defer func() {
		if !stopped {
			stop()
		}
	}()
	next := func() int {
		select {
		case e := <-heard:
			return e
		case <-time.After(time.Second):
			return noEvent
		}
	}
	for i := range 5 {
		keybd.Call(vkRCtrl, 0, 1, 0)
		down := next()
		held := rctrlHeld.Load()
		keybd.Call(vkRCtrl, 0, 3, 0)
		if got := []int{down, next()}; !slices.Equal(got, []int{evKeyDown, evKeyUp}) || !held {
			// Down now: the key went past the listener. Up: it never came.
			state, _, _ := user32.NewProc("GetAsyncKeyState").Call(vkRCtrl)
			time.Sleep(160 * time.Millisecond)
			keybd.Call(vkRCtrl, 0, 1, 0)
			again := []int{next()}
			keybd.Call(vkRCtrl, 0, 3, 0)
			again = append(again, next())
			t.Fatalf("press %d: heard %v, held %v; the key's state %#x; one more press: %v", i+1, got, held, state, again)
		}
		time.Sleep(160 * time.Millisecond) // past the bounce guard
	}
	if len(heard) != 0 {
		t.Errorf("%d events too many", len(heard))
	}
	stop()
	stopped = true
	if rctrlHeld.Load() {
		t.Error("still held after the voice ended")
	}
}
