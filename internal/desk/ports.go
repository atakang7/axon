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

	"github.com/atakang7/axon/v2/internal/timers"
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

// Timers are the user's timers, wherever they are kept.
type Timers interface {
	Set(ctx context.Context, d time.Duration, label string) (timers.Timer, error)
	List(ctx context.Context) ([]timers.Timer, error)
	// Cancel takes an ID, what the timer is for, or "all".
	Cancel(ctx context.Context, which string) (int, error)
}
