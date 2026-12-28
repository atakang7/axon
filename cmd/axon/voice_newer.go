package main

import (
	"context"
	"errors"
	"os"
	"syscall"
	"time"

	"github.com/atakang7/axon/v2/internal/update"
)

// The daemon puts a new release in place while the voice runs. The voice makes
// room for it by itself, while nobody talks to it.

// voiceRests is how long nobody has needed the voice before it may be
// replaced: until then "again" still has something to repeat.
var voiceRests = 5 * time.Minute

// newerEvery is how often the voice looks at its own program file.
var newerEvery = 30 * time.Second

var errNewerVoice = errors.New("a newer axon voice takes over")

// renewed reports whether this voice made room for a newer one.
func (c *voiceCtl) renewed() bool {
	select {
	case <-c.newer:
		return true
	default:
		return false
	}
}

// watchForNewer asks this voice to make room once another program that runs
// stands where its own was, whoever put it there.
func (c *voiceCtl) watchForNewer() {
	exe, err := executable()
	if err != nil {
		return
	}
	first, err := os.Stat(exe)
	if err != nil {
		return
	}
	same := func(a, b os.FileInfo) bool { return a.Size() == b.Size() && a.ModTime().Equal(b.ModTime()) }
	last, tried, runs := first, first, false
	for {
		select {
		case <-c.newer:
			return
		case <-time.After(c.looks):
		}
		now, err := os.Stat(exe)
		if err != nil {
			continue
		}
		settled := same(now, last) // else it may still be written
		last = now
		if !settled || same(now, first) {
			continue
		}
		if !same(now, tried) {
			tried, runs = now, update.Runs(context.Background(), exe) == nil
		}
		if runs {
			c.post(vevent{kind: evRenew})
		}
	}
}

// becomeNewerVoice starts the program that now stands where this one was.
func becomeNewerVoice(j *voiceHub) error {
	if exe, err := executable(); err == nil {
		// Whoever keeps the voice running still holds the right process.
		_ = syscall.Exec(exe, append([]string{exe}, os.Args[1:]...), os.Environ())
	}
	return runVoice(j, false) // Windows cannot do that: start it on its own
}
