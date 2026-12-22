//go:build !linux && !darwin && !windows

package proctree

// born is unknown here, so nothing left running is ended.
func born(int) string { return "" }
