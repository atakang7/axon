package session

import "github.com/atakang7/axon/v2/internal/tools"

// The tools a talk knows by name, beside those of internal/tools.
const (
	toolGoal     = "goal"
	ToolTask     = "todo_write"
	ToolDelegate = "delegate_file"
)

// IsWriteTool reports whether a tool changes files.
func IsWriteTool(name string) bool {
	return name == tools.Write || name == tools.Edit || name == ToolDelegate
}
