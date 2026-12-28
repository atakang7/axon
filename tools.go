package axon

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

const (
	toolRead       = "read_file"
	toolWrite      = "write_file"
	toolEdit       = "edit"
	toolExec       = "bash"
	toolBashOutput = "bash_output"
	toolKillShell  = "kill_shell"
	toolSearch     = "grep"
	toolGlob       = "glob"
	toolGoal       = "goal"
	toolTask       = "todo_write"
)

// isWriteTool reports whether a tool changes files.
func isWriteTool(name string) bool {
	return name == toolWrite || name == toolEdit || name == toolDelegate
}

const (
	searchLiteral = "literal"
	searchRegex   = "regex"
)

// ---------------------------------------------------------------------------
// Schema helpers
// ---------------------------------------------------------------------------

type props = map[string]map[string]any

func obj(typ string, p props, required []string) map[string]any {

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

func arr(items map[string]any) map[string]any {

	return map[string]any{"type": "array", "items": items}
}

func strSchema(desc string) map[string]any {

	return map[string]any{"type": "string", "description": desc}
}

func intSchema(desc string) map[string]any {

	return map[string]any{"type": "integer", "description": desc}
}

func boolSchema(desc string) map[string]any {

	return map[string]any{"type": "boolean", "description": desc}
}

func enumSchema(desc string, values ...string) map[string]any {

	vs := make([]any, len(values))
	for i, v := range values {
		vs[i] = v
	}
	return map[string]any{"type": "string", "description": desc, "enum": vs}
}
