package terminal

import (
	"context"
	"io"
	"net"
	"os"
	"testing"

	"github.com/atakang7/axon/v2/coder/host"
	"github.com/atakang7/axon/v2/coder/host/hosttest"
	"github.com/atakang7/axon/v2/coder/serve"
	"github.com/atakang7/axon/v2/daemon/client"
	axon "github.com/atakang7/axon/v2/runtime"
)

// No test agent shows up on this computer.
func TestMain(m *testing.M) {
	host.Announce = func(string) func(axon.Activity) { return nil }
	// The agent, without a daemon to start it.
	openAgent = func(_ context.Context, l host.Launch, _ client.WindowAsk) (io.ReadWriteCloser, error) {
		srv := serve.New(context.Background(), l)
		here, there := net.Pipe()
		go func() {
			defer srv.Close()
			_ = srv.Serve(there)
		}()
		return here, nil
	}
	os.Exit(hosttest.Main(m))
}
