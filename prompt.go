package axon

import (
	"strings"
)

// buildSystemPrompt composes the system message: the embedder's role text,
// then the one rule about tools that the tool definitions themselves cannot
// express.
//
// It deliberately does NOT restate the tool catalog. Every request already
// carries the same tools in its "tools" field — name, description and full
// JSON Schema — put there by toolSpecs at the call boundary. Writing them
// into the system message as well bought nothing and was charged for twice:
// on axon's seven built-ins the duplicate catalog was ~8.4KB against a
// ~2.2KB role prompt, so roughly 2,100 tokens of every single request, on
// every call of every turn, restated what the API field beneath it already
// said. The model reads the native definitions structurally; it does not need
// them again as prose.
//
// The instruction below stays, because it is the one thing the tools field
// genuinely cannot say. Some providers hand back a model's native tool-call
// syntax as ordinary content instead of parsing it into tool_calls, and a
// turn that receives one reads as "the model is done" — see model.Unusable,
// which exists to catch exactly that. Telling the model to use the real API
// makes the leak rarer; catching it makes the leak survivable.
func buildSystemPrompt(rolePromptText string, _ []Tool) string {
	var b strings.Builder

	b.WriteString(strings.TrimRight(rolePromptText, "\n"))
	b.WriteString("\n\nCall tools through the tool-calling API; a call written as text does not run.")

	return strings.TrimRight(b.String(), "\n")
}
