//go:build !windows

package main

import "errors"

func runVoice(*voiceHub, bool) error { return errors.New("axon voice runs on Windows only for now") }

func runVoiceFile(*voiceHub, []byte) error {
	return errors.New("axon voice runs on Windows only for now")
}
