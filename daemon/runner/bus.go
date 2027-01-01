// Package runner implements Axon's OS-agnostic Universal Runner Bus ("USB-C for
// Coding Agents"), allowing control.Manager and Voice to drive Axon, Claude Code, Codex, and Antigravity identically across
// Windows, macOS, and Linux.
package runner

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/atakang7/axon/v2/daemon/control"
)

// RunnerInfo reports availability and capabilities of one registered runner.
type RunnerInfo struct {
	Kind      string `json:"kind"`      // "axon", "claude", "codex", "antigravity"
	Label     string `json:"label"`     // Human display name
	Available bool   `json:"available"` // Installed / reachable on this machine
	Detail    string `json:"detail,omitempty"`
}

// Driver adapts one coding agent runtime to control.WorkerHandle.
type Driver interface {
	Kind() string
	Info() RunnerInfo
	Open(ctx context.Context, spec control.SpawnSpec, sessionID string) (control.WorkerHandle, error)
}

// FuncDriver wraps a control.WorkerFactory (such as the native embedded Axon
// worker factory) as a Driver.
type FuncDriver struct {
	RunnerKind  string
	RunnerLabel string
	Factory     control.WorkerFactory
}

func (f FuncDriver) Kind() string { return f.RunnerKind }

func (f FuncDriver) Info() RunnerInfo {
	return RunnerInfo{
		Kind:      f.RunnerKind,
		Label:     f.RunnerLabel,
		Available: f.Factory != nil,
		Detail:    "native in-process Axon engine",
	}
}

func (f FuncDriver) Open(ctx context.Context, spec control.SpawnSpec, sessionID string) (control.WorkerHandle, error) {
	if f.Factory == nil {
		return nil, fmt.Errorf("runner %q factory is nil", f.RunnerKind)
	}
	return f.Factory(ctx, spec, sessionID)
}

// Bus multiplexes SpawnSpecs across registered runner Drivers by spec.Runner.
type Bus struct {
	mu          sync.RWMutex
	drivers     map[string]Driver
	defaultKind string
}

// NewBus constructs a Universal Runner Bus with defaultKind (typically "axon")
// and pre-registers external CLI/HTTP drivers alongside any provided drivers.
func NewBus(defaultKind string, drivers ...Driver) *Bus {
	if strings.TrimSpace(defaultKind) == "" {
		defaultKind = "axon"
	}
	b := &Bus{
		drivers:     map[string]Driver{},
		defaultKind: strings.ToLower(strings.TrimSpace(defaultKind)),
	}
	for _, d := range drivers {
		if d != nil {
			b.Register(d)
		}
	}
	return b
}

// NewStandardBus registers the native Axon factory plus Claude Code, Codex, and
// Antigravity drivers out of the box.
func NewStandardBus(axonFactory control.WorkerFactory, baseFolder string, mayFetch MayFetch) *Bus {
	return NewBus("axon",
		FuncDriver{RunnerKind: "axon", RunnerLabel: "Axon", Factory: axonFactory},
		NewClaudeDriver(baseFolder, mayFetch),
		NewCodexDriver(baseFolder, mayFetch),
		NewAntigravityDriver(baseFolder),
	)
}

// Register adds or replaces a runner Driver on the Bus.
func (b *Bus) Register(d Driver) {
	if d == nil {
		return
	}
	b.mu.Lock()
	b.drivers[strings.ToLower(strings.TrimSpace(d.Kind()))] = d
	b.mu.Unlock()
}

// List returns availability metadata for all registered runners in deterministic order.
func (b *Bus) List() []RunnerInfo {
	b.mu.RLock()
	out := make([]RunnerInfo, 0, len(b.drivers))
	for _, d := range b.drivers {
		out = append(out, d.Info())
	}
	b.mu.RUnlock()
	order := map[string]int{"axon": 0, "claude": 1, "codex": 2, "antigravity": 3}
	sort.Slice(out, func(i, j int) bool {
		oi, okI := order[out[i].Kind]
		oj, okJ := order[out[j].Kind]
		if okI && okJ {
			return oi < oj
		}
		return out[i].Kind < out[j].Kind
	})
	return out
}

// Factory returns a control.WorkerFactory that dispatches each worker to the
// requested runner Driver (spec.Runner).
func (b *Bus) Factory() control.WorkerFactory {
	return func(ctx context.Context, spec control.SpawnSpec, sessionID string) (control.WorkerHandle, error) {
		kind := strings.ToLower(strings.TrimSpace(spec.Runner))
		if kind == "" {
			kind = b.defaultKind
		}
		// Normalize friendly aliases ("claude-code" -> "claude", "agy" -> "antigravity").
		switch kind {
		case "claude-code", "claudecode":
			kind = "claude"
		case "openai-codex":
			kind = "codex"
		case "agy":
			kind = "antigravity"
		}
		b.mu.RLock()
		drv, ok := b.drivers[kind]
		b.mu.RUnlock()
		if !ok {
			return nil, fmt.Errorf("runner: unknown runner %q (supported: axon, claude, codex, antigravity)", kind)
		}
		return drv.Open(ctx, spec, sessionID)
	}
}
