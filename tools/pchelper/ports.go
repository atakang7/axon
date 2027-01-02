// Package pchelper is pc-helper, the agent whose job is the machine it runs on:
// its speakers, windows, clipboard, screen, Chrome and short commands. Others
// send it what you want done. The daemon runs it and asks you before it reaches
// outside; this package only knows how, and which of its jobs change nothing.
package pchelper

import (
	"time"
)

// AudioStatus reports real-time system speaker state, including whether audio
// is physically playing right now (measured via hardware peak meter).
type AudioStatus struct {
	VolumePercent  int     `json:"volume_percent"`
	Muted          bool    `json:"muted"`
	PeakLevel      float64 `json:"peak_level"`
	IsPlayingAudio bool    `json:"is_playing_audio"`
}

// WindowInfo describes one visible top-level desktop window.
type WindowInfo struct {
	Handle uintptr `json:"handle"`
	PID    int     `json:"pid"`
	Title  string  `json:"title"`
	Active bool    `json:"active"`
}

// AudioController controls master volume, mute, media transport keys, and
// reads real-time speaker output peak levels.
type AudioController interface {
	Status() (AudioStatus, error)
	SetVolume(percent int) error
	SetMuted(muted bool) error
	MediaKey(action string) error // "play_pause", "next", "prev", "stop", "vol_up", "vol_down", "mute"
}

// DesktopController manages windows, app/URL launching, clipboard, and screen capture.
type DesktopController interface {
	ListWindows() ([]WindowInfo, error)
	FocusWindow(titleQuery string) (WindowInfo, error)
	CloseWindow(titleQuery string) (WindowInfo, error)
	OpenTarget(urlOrPath string) error
	GetClipboard() (string, error)
	SetClipboard(text string) error
	CaptureScreenPNG(outPath string) (string, error)
	// IdleFor is how long the keyboard and mouse have been untouched.
	IdleFor() (time.Duration, error)
}
