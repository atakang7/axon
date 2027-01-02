//go:build windows

package voice

import (
	"testing"
	"time"
)

// Headphones pulled out in the middle of a sentence: the voice must not wait
// for sound that will never finish.
func TestAnUnpluggedSpeakerDoesNotHangTheVoice(t *testing.T) {
	now := time.Now()
	var h playHead
	step := func(d time.Duration, at uint32, waiting, paused bool) bool {
		now = now.Add(d)
		return h.stuck(now, at, waiting, paused)
	}
	for at := range uint32(10) {
		if step(time.Second, at, true, false) {
			t.Fatal("given up while it plays")
		}
	}
	if step(time.Minute, 9, true, true) || step(time.Second, 9, true, false) {
		t.Fatal("given up on something the user paused")
	}
	if step(time.Minute, 9, false, false) || step(time.Second, 9, true, false) {
		t.Fatal("given up while waiting for the next sentence")
	}
	if !step(1500*time.Millisecond, 9, true, false) {
		t.Fatal("still waiting for a speaker that is gone")
	}
}
