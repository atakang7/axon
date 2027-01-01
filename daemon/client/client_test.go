package client

import (
	"testing"

	"github.com/atakang7/axon/v2/acp/home"
)

func TestThisMachinesDaemonIsFoundWhereItListens(t *testing.T) {
	for listen, want := range map[string]string{
		"":                "127.0.0.1:19336",
		"0.0.0.0:20000":   "127.0.0.1:20000",
		"[::]:20000":      "127.0.0.1:20000",
		":20000":          "127.0.0.1:20000",
		"100.64.0.2:2000": "100.64.0.2:2000",
	} {
		t.Setenv("AXON_ENV_LISTEN", listen)
		if got := home.Addr(); got != want {
			t.Errorf("listening on %q: got %q, want %q", listen, got, want)
		}
	}
}
