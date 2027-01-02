package host

import (
	"testing"
)

func TestMaxIterationsFromEnv(t *testing.T) {
	t.Setenv("AXON_MAX_ITERATIONS", "")
	t.Setenv("AXON_MAX_ITERATIONS", "7")
	if maxIterationsFromEnv() != 7 {
		t.Error("AXON_MAX_ITERATIONS")
	}
	t.Setenv("AXON_MAX_ITERATIONS", "x")
	if maxIterationsFromEnv() != 400 {
		t.Error("default")
	}
}
