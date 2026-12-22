package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2"
	"github.com/atakang7/axon/v2/internal/config"
	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/cycle"
	"github.com/atakang7/axon/v2/internal/proof"
	"github.com/atakang7/axon/v2/internal/runner"
	"github.com/atakang7/axon/v2/internal/state"
	"github.com/atakang7/axon/v2/internal/undo"
)

// newEnvControl assembles what `axon env` runs agents with: every runner
// (axon, Claude Code, Codex, Antigravity), proof after each turn, the other
// machines, state that survives a restart, and cycles on top.
func newEnvControl(opts envFlags, axonWorkers control.WorkerFactory, stateDir string) (*control.Manager, *cycle.Engine) {
	if stateDir != "" { // before anything new can start in the same folders
		runner.EndLeftovers(filepath.Join(stateDir, "running.json"))
	}
	bus := runner.NewStandardBus(axonWorkers, opts.folder)
	mgr := control.NewManager(opts.name, bus.Factory())
	mgr.SetRunners(bus.Ready)
	mgr.SetOnline(isOnline)
	if stateDir != "" {
		st, err := state.Open(stateDir)
		if err == nil {
			err = mgr.EnablePersistence(st)
		}
		if err != nil {
			// Without saved state the daemon still works; the file is left as it is.
			fmt.Fprintf(os.Stderr, "axon env: agents and cycles will not survive a restart: %v\n", err)
		}
	}
	mgr.SetProofHook(envProofHook(opts.folder))
	if stateDir != "" {
		mgr.KeepCopies(&undo.Store{Dir: filepath.Join(stateDir, "copies"), Not: []string{opts.folder, filepath.Join(opts.folder, "projects")}}, workFolder(opts.folder))
	}
	if stateDir != "" {
		mgr.KeepRecord(filepath.Join(stateDir, "record.json"))
	}
	mgr.SetPeerDiscovery(envPeers(opts))
	resolve := func(ctx context.Context, machine string) control.ControlPlane {
		m := strings.TrimSpace(machine)
		if strings.EqualFold(m, "local") || strings.EqualFold(m, mgr.Machine()) {
			return mgr
		}
		if cli, ok := mgr.ResolvePeerClient(ctx, m); ok {
			return cli
		}
		return nil
	}
	// After EnablePersistence: the engine reads its saved cycles right here.
	cycles := cycle.NewEngine(mgr, resolve, mgr)
	mgr.SetChecked(cycles.Start, cycles.GoOn, cycles.Working)
	mgr.TellCutOff(cycles.CutOff())
	mgr.WaitForLimits()
	return mgr, cycles
}

// envStateDir is where the daemon keeps its agents, cards and cycles.
func envStateDir() string {
	dir := config.UserDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "env-state")
}

// envProofHook packages each finished turn, except a cycle verifier's.
func envProofHook(folder string) control.ProofHook {
	collect := proof.NewCollector("", proof.NodeShotScreenshotter(axon.ShotScript())).Hook()
	where := workFolder(folder)
	return func(ctx context.Context, st control.AgentState, t control.Turn) *control.WorkCard {
		if st.Role == cycle.RoleVerifier {
			return nil
		}
		st.Cwd = where(st)
		return collect(ctx, st, t)
	}
}

// workFolder says where an agent works. One spawned by project name has no
// folder of its own in its state.
func workFolder(folder string) func(control.AgentState) string {
	return func(st control.AgentState) string {
		if st.Cwd == "" && st.Project != "" {
			if dir := runner.WorkDir(folder, control.SpawnSpec{Project: st.Project}); dir != folder {
				return dir
			}
		}
		return st.Cwd
	}
}

// envPeersFor is how long a peer list is reused: finding them probes the
// network, and the preview proxy asks on every request.
var envPeersFor = 30 * time.Second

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
			if envs := axon.FindEnvs(ctx, opts.folder); envs != nil {
				for _, e := range envs.Discover(ctx) {
					if strings.EqualFold(e.Name, opts.name) || !e.Known() {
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
