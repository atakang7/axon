// Package axon is the vocabulary an embedder builds with: the types you
// construct, implement or inspect when you use the runtime in
// github.com/atakang7/axon/agent.
//
// It exists as its own package for one reason. Everything below the public
// API lives under internal/, which makes it unreachable — and also makes it
// undocumentable: `go doc agent.Tool` on an alias into an internal package
// prints the alias and stops, so a caller could not discover that a Tool has a
// Name, a Schema or an Fn without reading the source. The types you have to
// build belong somewhere you can read about them.
//
// This package is a leaf. It holds no behaviour, imports nothing from this
// module, and every layer above may import it.
//
//	model, err := axon.Model(...)   // implement, or use agent.OpenAI
//	tool := axon.Tool{...}          // construct
//	agent.New(agent.Config{...})    // drive
package axon

import (
	"context"
	"encoding/json"

	"github.com/atakang7/axon/v2/internal/helpers"
)

type Tool struct {
	// Name is what the model calls. Required. It must not collide with a
	// built-in the agent still has (read, write, exec, search, task,
	// bash_output, kill_shell) — a built-in removed via Config.ExcludeBuiltins
	// frees its name.
	Name string

	// Description tells the model when to reach for this tool. Optional, but a
	// tool the model cannot tell apart from the others will not get called.
	Description string

	// Schema is the JSON Schema for Fn's arguments. Required; use
	// map[string]any{"type": "object"} for a tool that takes none. It is not
	// optional because providers disagree about what a null parameter schema
	// means, and the disagreement surfaces as a rejected request.
	Schema map[string]any

	// Fn runs the tool. The context is turn-scoped: it is cancelled when the
	// turn is interrupted, so long-running work should honour it.
	Fn func(ctx context.Context, args json.RawMessage) (string, error)
}

// MCPServer says how a helper is started: a program that gives the agent more
// tools over the Model Context Protocol. It ends with the agent.
type MCPServer = helpers.Server
