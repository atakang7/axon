package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/atakang7/axon/v2/daemon/trust"
)

// A window on this machine asks the daemon for an agent at WindowPath, and the
// connection then speaks ACP with it.
const (
	WindowPath     = "/v1/window"
	WindowProtocol = "axon-acp"
)

// WindowAsk is where and how the agent runs, or the PID of one that already does.
type WindowAsk struct {
	PID  int      `json:"pid,omitempty"`
	Dir  string   `json:"dir"`
	Args []string `json:"args,omitempty"`
	Env  []string `json:"env,omitempty"`
}

// ErrNoDaemon says nothing answers on this machine.
var ErrNoDaemon = errors.New("no axon daemon answers on this machine")

// Window opens an agent through this machine's daemon.
func Window(ctx context.Context, ask WindowAsk) (io.ReadWriteCloser, error) {
	keys, err := trust.Open("", MachineName())
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(ask)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, trust.URL(LocalAddr())+WindowPath, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", WindowProtocol)
	resp, err := keys.Client(0).Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNoDaemon, err)
	}
	if resp.StatusCode == http.StatusSwitchingProtocols {
		if rw, ok := resp.Body.(io.ReadWriteCloser); ok {
			return rw, nil
		}
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, errors.New("the axon daemon here is an older release; it restarts by itself once its agents are done")
	}
	said, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	return nil, fmt.Errorf("the axon daemon said: %s", strings.TrimSpace(string(said)))
}
