package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/coding/config"
	"github.com/atakang7/axon/v2/env/client"
	"github.com/atakang7/axon/v2/env/control"
	"github.com/atakang7/axon/v2/env/runner"
	"github.com/atakang7/axon/v2/env/state"
	"github.com/atakang7/axon/v2/plug/tailscale"
)

// newEnvControl assembles what `axon env` runs agents with: every runner
// (axon, Claude Code, Codex, Antigravity), the other machines, and state that
// survives a restart.
func newEnvControl(opts envFlags, axonWorkers control.WorkerFactory, stateDir string) *control.Manager {
	mgr := control.NewManager(opts.name, runner.NewStandardBus(axonWorkers, opts.folder).Factory())
	if stateDir != "" {
		st, err := state.Open(stateDir)
		if err == nil {
			err = mgr.EnablePersistence(st)
		}
		if err != nil {
			// Without saved state the daemon still works; the file is left as it is.
			fmt.Fprintf(os.Stderr, "axon env: agents will not survive a restart: %v\n", err)
		}
	}
	mgr.SetProjectDir(func(project string) string {
		if dir := runner.WorkDir(opts.folder, control.SpawnSpec{Project: project}); dir != opts.folder {
			return dir
		}
		return ""
	})
	mgr.SetPeerDiscovery(envPeers(opts))
	return mgr
}

// envStateDir is where the daemon keeps its agents and cards.
func envStateDir() string {
	dir := config.UserDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "env-state")
}

// envPeersFor is how long a peer list is reused: finding them probes the
// network, and the proxy asks on every request.
const envPeersFor = 30 * time.Second

// envPeers lists this machine and every other daemon axon can reach.
func envPeers(opts envFlags) func(context.Context) []control.PeerNode {
	var (
		mu   sync.Mutex
		last []control.PeerNode
		at   time.Time
	)
	return func(ctx context.Context) []control.PeerNode {
		mu.Lock()
		defer mu.Unlock()
		if last == nil || time.Since(at) > envPeersFor {
			last = []control.PeerNode{{Name: opts.name, Folder: opts.folder, Local: true, Online: true}}
			if envs := client.Find(ctx, opts.folder); envs != nil {
				envs.TrustPeer = tailscale.IsPeer
				for _, e := range envs.Discover(ctx) {
					if strings.EqualFold(e.Name, opts.name) || !e.Trusted() {
						continue
					}
					last = append(last, control.PeerNode{Name: e.Name, BaseURL: "http://" + e.Addr, OS: e.OS,
						Folder: e.Folder, Tools: e.Has, Token: envs.Token})
				}
			}
			at = time.Now()
		}
		return append([]control.PeerNode(nil), last...) // callers mark who is online
	}
}

// workingAgents counts agents in the middle of a turn, so an update restart
// waits for them.
func workingAgents(mgr *control.Manager) int {
	list, _ := mgr.List(context.Background())
	n := 0
	for _, a := range list {
		if a.Status == control.StatusWorking {
			n++
		}
	}
	return n
}
