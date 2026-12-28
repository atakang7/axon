// Package tools is what an agent can do on a computer: read, change and find
// files, run commands, watch the ones that go on, and look at a page. Each is a
// Tool that works alone. It is handed the folder it works in and its limits, and
// knows nothing of the agent that calls it.
package tools

import (
	"context"
	"encoding/json"
	"time"
)

// Tool is something an agent can do.
type Tool struct {
	// Name is what the model calls. Required. It must not collide with a
	// built-in the agent still has; one removed via Config.ExcludeBuiltins frees
	// its name.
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

// Limits are the caps the tools obey. They are set once for an agent and handed
// down, so two agents in one program can have different ones, and a tool never
// gets near the settings with their keys.
type Limits struct {
	// ExecTimeout is the default foreground exec timeout.
	ExecTimeout time.Duration

	// ExecMaxTimeout caps any timeout the model asks for.
	ExecMaxTimeout time.Duration

	// ExecOutputBytes caps the output of a single foreground exec.
	ExecOutputBytes int

	// ExecTailLines is the default number of trailing lines kept from a
	// command whose output exceeded the cap.
	ExecTailLines int

	// ExecMaxTailLines caps the tail size the model may request.
	ExecMaxTailLines int

	// ExecKillGrace bounds how long a killed command's output copier is
	// waited on before it is abandoned.
	ExecKillGrace time.Duration

	// BashOutputMaxBytes caps one background-shell poll.
	BashOutputMaxBytes int

	// SearchTimeout bounds a single ripgrep invocation.
	SearchTimeout time.Duration

	// SearchMaxMatches caps how many matches one search returns.
	SearchMaxMatches int

	// SearchOutputBytes caps the total byte size of a search result.
	SearchOutputBytes int
}

// DefaultLimits are the caps for whoever has no settings of its own.
func DefaultLimits() Limits {
	return Limits{
		ExecTimeout:        2 * time.Minute,
		ExecMaxTimeout:     10 * time.Minute,
		ExecOutputBytes:    12000,
		ExecTailLines:      80,
		ExecMaxTailLines:   500,
		ExecKillGrace:      2 * time.Second,
		BashOutputMaxBytes: 32 << 10,
		SearchTimeout:      30 * time.Second,
		SearchMaxMatches:   100,
		SearchOutputBytes:  12000,
	}
}

type progressKey struct{}

// WithProgress has a tool run with ctx tell each step to report as it works.
func WithProgress(ctx context.Context, report func(step string)) context.Context {
	return context.WithValue(ctx, progressKey{}, report)
}

func report(ctx context.Context, step string) {
	if tell, ok := ctx.Value(progressKey{}).(func(string)); ok {
		tell(step)
	}
}

// ---------------------------------------------------------------------------
// Capabilities
// ---------------------------------------------------------------------------

// Workspace is the directory a tool operates in, plus the ledger it records
// mutations to so they can be undone. Read, write, search and exec take this
// and nothing else — none of them can see the conversation.
type Workspace interface {
	// Dir is the absolute working directory commands run in.
	Dir() string
	// ResolvePath turns a possibly-relative path into an absolute one,
	// interpreted against Dir.
	ResolvePath(path string) string
	// RecordEdit stores the pre-edit contents of path so the write can be
	// reverted. The post-edit contents are not passed: reverting means writing
	// before back, and the file on disk already holds the new version.
	RecordEdit(path, before string)
}

// creationRecorder is a Workspace that can also record a write that creates
// a file, so undoing it removes the file instead of leaving it empty.
type creationRecorder interface {
	RecordCreate(path string)
}

// recordWrite records a write to abs whose previous contents were before;
// existed is false when the write creates the file.
func recordWrite(ws Workspace, abs, before string, existed bool) {
	if cr, ok := ws.(creationRecorder); ok && !existed {
		cr.RecordCreate(abs)
		return
	}
	ws.RecordEdit(abs, before)
}

// ---------------------------------------------------------------------------
// Tool surface — public types and constants
// ---------------------------------------------------------------------------

// The names the model calls the tools by.
const (
	Read       = "read_file"
	Write      = "write_file"
	Edit       = "edit"
	Exec       = "bash"
	BashOutput = "bash_output"
	KillShell  = "kill_shell"
	Search     = "grep"
	Glob       = "glob"
)

const (
	searchLiteral = "literal"
	searchRegex   = "regex"
)

// ---------------------------------------------------------------------------
// Schema helpers
// ---------------------------------------------------------------------------

type Props = map[string]map[string]any

func ObjectSchema(typ string, p Props, required []string) map[string]any {

	m := map[string]any{"type": typ, "additionalProperties": false}
	if p != nil {
		mp := map[string]any{}
		for k, v := range p {
			mp[k] = v
		}
		m["properties"] = mp
	}
	if len(required) > 0 {
		m["required"] = required
	}
	return m
}

func ArraySchema(items map[string]any) map[string]any {

	return map[string]any{"type": "array", "items": items}
}

func StringSchema(desc string) map[string]any {

	return map[string]any{"type": "string", "description": desc}
}

func IntSchema(desc string) map[string]any {

	return map[string]any{"type": "integer", "description": desc}
}

func BoolSchema(desc string) map[string]any {

	return map[string]any{"type": "boolean", "description": desc}
}

func EnumSchema(desc string, values ...string) map[string]any {

	vs := make([]any, len(values))
	for i, v := range values {
		vs[i] = v
	}
	return map[string]any{"type": "string", "description": desc, "enum": vs}
}
