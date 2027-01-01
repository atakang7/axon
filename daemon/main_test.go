package daemon

import (
	"os"
	"testing"
)

// A test never installs programs on the machine it runs on.
func TestMain(m *testing.M) {
	os.Setenv("AXON_ENV_INSTALL", "off")
	os.Exit(m.Run())
}
