package axon

import "github.com/atakang7/axon/v2/internal/tools"

// The tools themselves live in internal/tools; these are the names the agent
// knows them by in its own record of what was done.
const (
	toolRead       = tools.Read
	toolWrite      = tools.Write
	toolEdit       = tools.Edit
	toolExec       = tools.Exec
	toolBashOutput = tools.BashOutput
	toolKillShell  = tools.KillShell
	toolSearch     = tools.Search
	toolGlob       = tools.Glob
	toolGoal       = "goal"
	toolTask       = "todo_write"
)

// isWriteTool reports whether a tool changes files.
func isWriteTool(name string) bool {
	return name == toolWrite || name == toolEdit || name == toolDelegate
}

// ShellName is the shell the agent's commands run in here.
func ShellName() string { return tools.ShellName() }

// ShotScript is the program that takes pictures of a page.
func ShotScript() []byte { return tools.ShotScript() }

// WriteFileAtomic replaces a file whole or not at all.
func WriteFileAtomic(path string, data []byte) error { return tools.WriteFileAtomic(path, data) }
