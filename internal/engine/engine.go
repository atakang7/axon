// Package engine defines the composable agent turn-loop primitives:
// per-turn TurnState, Hook middleware, and HookChain.
//
// Behavioral policies (budget warnings, output-repair nudges, verification
// gates, review gates, repeat guards, async advisors) implement Hook rather
// than being hardcoded into the turn loop.
package engine

import (
	"context"
	"encoding/json"
	"time"
)

// Decision is what a Hook instructs the loop to do next.
type Decision int

const (
	// Continue proceeds with normal loop execution.
	Continue Decision = iota
	// RetryWithNote appends Note to the next model call and re-runs the turn step.
	RetryWithNote
	// RefuseTool blocks a tool call and returns Note as the tool result.
	RefuseTool
	// Stop terminates the turn immediately with Note/Err.
	Stop
)

// Verdict is the outcome returned by a Hook.
type Verdict struct {
	Decision Decision
	Note     string
	Info     string
	Err      error
}

// TurnState holds mutable per-turn scratch state so long-lived runner structs
// stay free of turn-scoped fields.
type TurnState struct {
	Turn          int
	Iteration     int
	MaxIterations int
	StartedAt     time.Time
	Notes         []string
	Counters      map[string]int
}

// NewTurnState initializes a fresh per-turn state.
func NewTurnState(turn, maxIterations int) *TurnState {
	return &TurnState{
		Turn:          turn,
		MaxIterations: maxIterations,
		StartedAt:     time.Now(),
		Counters:      map[string]int{},
	}
}

// AddNote appends a one-shot note for the next model request.
func (s *TurnState) AddNote(note string) {
	if note != "" {
		s.Notes = append(s.Notes, note)
	}
}

// DrainNotes returns and clears all pending one-shot notes.
func (s *TurnState) DrainNotes() []string {
	out := s.Notes
	s.Notes = nil
	return out
}

// Inc increments a named per-turn counter and returns the new value.
func (s *TurnState) Inc(key string) int {
	if s.Counters == nil {
		s.Counters = map[string]int{}
	}
	s.Counters[key]++
	return s.Counters[key]
}

// ModelReply is the minimal view of a model response inspected by AfterModel hooks.
type ModelReply struct {
	Content   string
	ToolCalls int
}

// ToolInvocation is the minimal view of a tool call inspected by BeforeTool/AfterTool hooks.
type ToolInvocation struct {
	Name   string
	Args   json.RawMessage
	Output string
	Err    error
}

// Hook plugs behavioral policies into the turn loop without modifying loop code.
type Hook interface {
	BeforeModel(ctx context.Context, st *TurnState) Verdict
	AfterModel(ctx context.Context, st *TurnState, reply ModelReply) Verdict
	BeforeTool(ctx context.Context, st *TurnState, call ToolInvocation) Verdict
	AfterTool(ctx context.Context, st *TurnState, call ToolInvocation) Verdict
}

// BaseHook provides no-op defaults so concrete hooks only override the phases
// they care about.
type BaseHook struct{}

func (BaseHook) BeforeModel(context.Context, *TurnState) Verdict                { return Verdict{} }
func (BaseHook) AfterModel(context.Context, *TurnState, ModelReply) Verdict     { return Verdict{} }
func (BaseHook) BeforeTool(context.Context, *TurnState, ToolInvocation) Verdict { return Verdict{} }
func (BaseHook) AfterTool(context.Context, *TurnState, ToolInvocation) Verdict  { return Verdict{} }

// HookChain runs an ordered slice of Hooks, stopping at the first non-Continue
// verdict.
type HookChain []Hook

func (c HookChain) BeforeModel(ctx context.Context, st *TurnState) Verdict {
	for _, h := range c {
		if h == nil {
			continue
		}
		if v := h.BeforeModel(ctx, st); v.Decision != Continue {
			return v
		}
	}
	return Verdict{}
}

func (c HookChain) AfterModel(ctx context.Context, st *TurnState, reply ModelReply) Verdict {
	for _, h := range c {
		if h == nil {
			continue
		}
		if v := h.AfterModel(ctx, st, reply); v.Decision != Continue {
			return v
		}
	}
	return Verdict{}
}

func (c HookChain) BeforeTool(ctx context.Context, st *TurnState, call ToolInvocation) Verdict {
	for _, h := range c {
		if h == nil {
			continue
		}
		if v := h.BeforeTool(ctx, st, call); v.Decision != Continue {
			return v
		}
	}
	return Verdict{}
}

func (c HookChain) AfterTool(ctx context.Context, st *TurnState, call ToolInvocation) Verdict {
	for _, h := range c {
		if h == nil {
			continue
		}
		if v := h.AfterTool(ctx, st, call); v.Decision != Continue {
			return v
		}
	}
	return Verdict{}
}
