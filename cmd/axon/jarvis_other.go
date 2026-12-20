//go:build !windows

package main

import "errors"

func runJarvis(*jarvis, bool) error { return errors.New("axon jarvis runs on Windows only for now") }

func playPCM([]byte, int) {}
