package terminal

import (
	"os"
	"testing"

	"github.com/atakang7/axon/v2/coder/host"
	"github.com/atakang7/axon/v2/coder/host/hosttest"
	axon "github.com/atakang7/axon/v2/runtime"
)

// No test agent shows up on this computer.
func TestMain(m *testing.M) {
	host.Announce = func(string) func(axon.Activity) { return nil }
	os.Exit(hosttest.Main(m))
}
