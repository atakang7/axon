//go:build !windows

package axon

import "testing"

func lockExclusive(t *testing.T, path string) { t.Skip("exclusive locks are a Windows test") }
