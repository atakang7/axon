// Package control keeps the agents the daemon started: their state, their queue
// of messages and their end.
package control

import (
	"context"

	"github.com/atakang7/axon/v2/acp/home"
)

// WorkerHandle is the runtime handle owned by Manager for one active agent
// (backed either by an in-process *axon.Agent or a managed OS worker process).
type WorkerHandle interface {
	PID() int
	Step(ctx context.Context, prompt string, onTool func(name string)) (string, error)
	Interrupt() bool
	Configure(patch home.ConfigPatch) error
	Close() error
}

// SessionHandle is a WorkerHandle whose runner names its own session (a Claude
// session, a Codex thread). The Manager saves that id, so the conversation
// continues after the daemon restarts.
type SessionHandle interface {
	RunnerSessionID() string
}

// MortalHandle is for a handle whose program can end by itself. A worker whose
// program is gone gets a new one, with the same conversation, on its next word.
type MortalHandle interface {
	Gone() bool
}

// WorkerFactory creates a live WorkerHandle for a normalized home.SpawnSpec and
// unique SessionID. Returning an error aborts Spawn cleanly with zero leaks.
type WorkerFactory func(ctx context.Context, spec home.SpawnSpec, sessionID string) (WorkerHandle, error)
