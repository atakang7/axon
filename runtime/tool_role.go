package axon

import "strings"

// toolRole is what a tool is for in the workflow. A session's history keeps
// only tool names, and an MCP server prefixes its own, so the role is derived
// from the name; roleOf is the only place that does it.
type toolRole uint8

const (
	rolePlain   toolRole = iota
	roleWriter           // changes files
	roleCouncil          // judges the result
	roleBrother          // the one lead asked for direction
	roleShot             // shows the result as an image
)

var servedRoles = map[string]toolRole{
	"council":         roleCouncil,
	"brother":         roleBrother,
	"screenshot":      roleShot,
	"view_image":      roleShot,
	"take_screenshot": roleShot,
}

func roleOf(name string) toolRole {
	switch name {
	case toolWrite, toolEdit, toolDelegate:
		return roleWriter
	}
	for base, role := range servedRoles {
		if name == base || strings.HasSuffix(name, "__"+base) || strings.HasSuffix(name, "."+base) {
			return role
		}
	}
	return rolePlain
}

func isWriteTool(name string) bool   { return roleOf(name) == roleWriter }
func isCouncilTool(name string) bool { return roleOf(name) == roleCouncil }
func isBrotherTool(name string) bool { return roleOf(name) == roleBrother }
func isShotTool(name string) bool    { return roleOf(name) == roleShot }

// callOrigin says who asked for a call. Only the model's own calls are part
// of the session; the runtime's are not, so an origin is never stored.
type callOrigin uint8

const (
	fromModel       callOrigin = iota
	fromMemory                 // learning from a finished run
	fromIdealCheck             // asking brother what the run should drive at
	fromReviewProbe            // checking that the reviewers are up
)

// ownCall is a call the runtime makes itself.
func ownCall(from callOrigin, id, name, args string) ToolCall {
	tc := ToolCall{ID: id, origin: from}
	tc.Function.Name, tc.Function.Arguments = name, args
	return tc
}
