//go:build !windows

package desk

import (
	"errors"
	"time"
)

var errUnsupportedOS = errors.New("desk: native desktop adapter not implemented on this OS")

func NewPlatformAudio() AudioController     { return stubAudio{} }
func NewPlatformDesktop() DesktopController { return stubDesktop{} }

type stubAudio struct{}

func (stubAudio) Status() (AudioStatus, error) { return AudioStatus{}, errUnsupportedOS }
func (stubAudio) SetVolume(int) error          { return errUnsupportedOS }
func (stubAudio) SetMuted(bool) error          { return errUnsupportedOS }
func (stubAudio) MediaKey(string) error        { return errUnsupportedOS }

type stubDesktop struct{}

func (stubDesktop) ListWindows() ([]WindowInfo, error)      { return nil, errUnsupportedOS }
func (stubDesktop) FocusWindow(string) (WindowInfo, error)  { return WindowInfo{}, errUnsupportedOS }
func (stubDesktop) CloseWindow(string) (WindowInfo, error)  { return WindowInfo{}, errUnsupportedOS }
func (stubDesktop) OpenTarget(string) error                 { return errUnsupportedOS }
func (stubDesktop) GetClipboard() (string, error)           { return "", errUnsupportedOS }
func (stubDesktop) SetClipboard(string) error               { return errUnsupportedOS }
func (stubDesktop) CaptureScreenPNG(string) (string, error) { return "", errUnsupportedOS }
func (stubDesktop) IdleFor() (time.Duration, error)         { return 0, errUnsupportedOS }
