package host

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/acp/piece"
	"github.com/atakang7/axon/v2/acp/walls"
	axon "github.com/atakang7/axon/v2/runtime"
)

// devices is what an agent sees of your machines when it starts.
type devices struct {
	daemon   bool           // one answers here, so the tools for them work
	machines []home.Machine // this one first
}

// findDevices looks for them. It never starts a daemon, and a machine without
// one must not feel the looking.
func findDevices(agent string) devices {
	if strings.EqualFold(strings.TrimSpace(os.Getenv("AXON_ENVS")), "off") {
		return devices{}
	}
	conn, err := net.DialTimeout("tcp", home.Addr(), 400*time.Millisecond)
	if err != nil {
		return devices{}
	}
	_ = conn.Close()
	daemon, err := home.OpenAgent(agent)
	if err != nil {
		return devices{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	machines, err := daemon.Machines(ctx)
	return devices{daemon: err == nil, machines: machines}
}

// deviceServer is the daemon's program with the tools for your other machines.
// It works beside the agent's sandbox and keeps to its walls.
func deviceServer(agent, wd string, bounds *walls.Walls) (axon.MCPServer, error) {
	exe, args, err := piece.Program(piece.Daemon)
	if err != nil {
		return axon.MCPServer{}, err
	}
	args = append(args, "tools", "-agent", agent, "-dir", wd)
	if bounds != nil {
		said, err := json.Marshal(bounds)
		if err != nil {
			return axon.MCPServer{}, err
		}
		args = append(args, "-walls", string(said))
	}
	return axon.MCPServer{Command: exe, Args: args, Beside: true}, nil
}
