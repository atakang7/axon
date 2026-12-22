// Package runner implements Axon's OS-agnostic Universal Runner Bus ("USB-C for
// Coding Agents"), allowing control.Manager, Cycles, Voice, and Control Center
// to drive Axon, Claude Code, Codex, and Antigravity identically across
// Windows, macOS, and Linux.
package runner

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"unicode"

	"github.com/atakang7/axon/v2/internal/control"
)

// RunnerInfo reports availability and capabilities of one registered runner.
type RunnerInfo struct {
	Kind      string   `json:"kind"`           // "axon", "claude"…
	Label     string   `json:"label"`          // Human display name
	Also      []string `json:"also,omitempty"` // other names it goes by
	Available bool     `json:"available"`      // Installed / reachable on this machine
	Detail    string   `json:"detail,omitempty"`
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
	order       []string // as they joined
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
func NewStandardBus(axonFactory control.WorkerFactory, baseFolder string) *Bus {
	return NewBus("axon",
		FuncDriver{RunnerKind: "axon", RunnerLabel: "Axon", Factory: axonFactory},
		NewClaudeDriver(baseFolder),
		NewCodexDriver(baseFolder),
		NewAntigravityDriver(baseFolder),
	)
}

// Register adds or replaces a runner Driver on the Bus.
func (b *Bus) Register(d Driver) {
	if d == nil {
		return
	}
	b.mu.Lock()
	kind := strings.ToLower(strings.TrimSpace(d.Kind()))
	if _, ok := b.drivers[kind]; !ok {
		b.order = append(b.order, kind)
	}
	b.drivers[kind] = d
	b.mu.Unlock()
}

// List returns availability metadata for all registered runners in the order they joined.
func (b *Bus) List() []RunnerInfo {
	b.mu.RLock()
	out := make([]RunnerInfo, 0, len(b.drivers))
	for _, kind := range b.order {
		out = append(out, b.drivers[kind].Info())
	}
	b.mu.RUnlock()
	return out
}

// Ready names the runners that can work here now, the usual one first.
func (b *Bus) Ready() []string {
	var out []string
	for _, r := range b.List() {
		if r.Available {
			out = append(out, r.Kind)
		}
	}
	return out
}

// Named is the runner a user means by said: its kind, its label or another name
// it goes by, however it is spelled. One nobody knows comes back as it was said.
func (b *Bus) Named(said string) string {
	want := letters(said)
	for _, r := range b.List() {
		for _, name := range append([]string{r.Kind, r.Label}, r.Also...) {
			if want != "" && letters(name) == want {
				return r.Kind
			}
		}
	}
	return strings.ToLower(strings.TrimSpace(said))
}

func letters(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

// Factory returns a control.WorkerFactory that dispatches each worker to the
// requested runner Driver (spec.Runner).
func (b *Bus) Factory() control.WorkerFactory {
	return func(ctx context.Context, spec control.SpawnSpec, sessionID string) (control.WorkerHandle, error) {
		kind := b.Named(spec.Runner)
		if kind == "" {
			kind = b.defaultKind
		}
		b.mu.RLock()
		drv, ok := b.drivers[kind]
		b.mu.RUnlock()
		if !ok {
			return nil, fmt.Errorf("there is no %q here to do the work, only %s", spec.Runner, strings.Join(b.Ready(), ", "))
		}
		return drv.Open(ctx, spec, sessionID)
	}
}
