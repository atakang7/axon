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
	"github.com/atakang7/axon/v2/internal/helpers"
	"github.com/atakang7/axon/v2/internal/tools"
)

// Tool is something the agent can do: a name and a description the model
// reads, and the function that runs when it asks.
type Tool = tools.Tool

// MCPServer says how a helper is started: a program that gives the agent more
// tools over the Model Context Protocol. It ends with the agent.
type MCPServer = helpers.Server
