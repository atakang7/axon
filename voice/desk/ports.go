// Package desk implements Axon Voice's direct computer sensing and actuation
// layer ("hands and eyes of her own") behind clean OS-agnostic interfaces:
//   - Audio control + real-time hardware speaker peak verification
//   - Window listing/focus/close, app/URL launching, clipboard access
//   - Native fast screen capture + pluggable vision inspection
//   - Direct Chrome Extension Hub browser/media control (YouTube, YT Music, tabs)
//   - Port checks, guarded quick shell inspection, reminders/timers, and web lookup
package desk

import (
	"context"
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

// VisionChecker analyzes a captured PNG image to answer a visual question.
type VisionChecker func(ctx context.Context, pngPath, question string) (string, error)

// TimerAlertFunc is invoked asynchronously when a user timer/reminder expires.
type TimerAlertFunc func(label string, duration time.Duration)

// TimerStore sets, lists, and cancels countdown timers (either in-memory or
// persisted inside the daemon).
type TimerStore interface {
	Set(duration time.Duration, label string) (ActiveTimer, error)
	List() []ActiveTimer
	Cancel(idOrAll string) int
}
