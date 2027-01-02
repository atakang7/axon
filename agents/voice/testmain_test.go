package voice

import (
	"os"
	"testing"
)

// TestMain isolates voice tests from this machine's running daemon and from
// the user's own voice config, memory, and call-count files.
func TestMain(m *testing.M) {
	for k, v := range map[string]string{
		"AXON_ENVS":           "off",
		"AXON_ENV_NEIGHBOURS": "off",
		"AXON_ENV_LISTEN":     "127.0.0.1:1",
	} {
		_ = os.Setenv(k, v)
	}
	own, err := os.MkdirTemp("", "axon-voice-test-config")
	if err != nil {
		panic(err)
	}
	_ = os.Setenv("XDG_CONFIG_HOME", own)
	_ = os.Unsetenv("AXON_ENV")
	ResetBoard()
	code := m.Run()
	_ = os.RemoveAll(own)
	os.Exit(code)
}
