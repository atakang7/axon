package cli

import (
	"context"
	"log"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/daemon/client"
	"github.com/atakang7/axon/v2/daemon/control"
	"github.com/atakang7/axon/v2/daemon/runner"
	"github.com/atakang7/axon/v2/daemon/state"
	"github.com/atakang7/axon/v2/daemon/trust"
	"github.com/atakang7/axon/v2/internal/datadir"
)

// newEnvControl assembles what `axon env` runs agents with: every runner
// (axon, Claude Code, Codex, Antigravity), the other machines, and state that
// survives a restart.
func newEnvControl(opts envFlags, keys *trust.Keys, axonWorkers control.WorkerFactory, mayFetch runner.MayFetch, stateDir string) *control.Manager {
	mgr := control.NewManager(opts.name, runner.NewStandardBus(axonWorkers, opts.folder, mayFetch).Factory())
	if stateDir != "" {
		st, err := state.Open(stateDir)
		if err == nil {
			err = mgr.EnablePersistence(st)
		}
		if err != nil {
			// Without saved state the daemon still works; the file is left as it is.
			log.Printf("axon env: agents will not survive a restart: %v", err)
		}
	}
	mgr.SetProjectDir(func(project string) string {
		if dir := runner.WorkDir(opts.folder, control.SpawnSpec{Project: project}); dir != opts.folder {
			return dir
		}
		return ""
	})
	mgr.SetPeerDiscovery(envPeers(opts, keys))
	return mgr
}

// envStateDir is where the daemon keeps its agents and cards.
func envStateDir() string { return filepath.Join(datadir.Config(), "env-state") }

// envPeersFor is how long a peer list is reused: finding them probes the
// network, and every word about a result asks for them.
const envPeersFor = 30 * time.Second

// envPeers lists this machine and every other daemon axon can reach.
func envPeers(opts envFlags, keys *trust.Keys) func(context.Context) []control.PeerNode {
	var (
		mu   sync.Mutex
		last []control.PeerNode
		at   time.Time
		road = keys.Client(10 * time.Second)
	)
	return func(ctx context.Context) []control.PeerNode {
		mu.Lock()
		defer mu.Unlock()
		if last == nil || time.Since(at) > envPeersFor {
			last = []control.PeerNode{{Name: opts.name, Local: true}}
			if envs := client.Find(ctx, keys, opts.folder); envs != nil {
				for _, e := range envs.Discover(ctx) {
					if strings.EqualFold(e.Name, opts.name) || !e.Trusted() || e.Waiting {
						continue
					}
					last = append(last, control.PeerNode{Name: e.Name, BaseURL: trust.URL(e.Addr), HTTP: road})
				}
			}
			at = time.Now()
		}
		return last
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
