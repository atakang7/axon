package axon

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Agent struct {
	crewState crewState // the workflow's own; reach it through crew()

	memory memoryTrack
	model  Model

	// titleCh delivers the model title computed off the critical path.
	titleCh chan string
	// repeats refuses a call that keeps returning the same result; see tool_guards.go.
	repeats repeatGuard
	// activity is what onActivity is told; see activity.go.
	activity   activityState
	onActivity func(Activity)
	// resultNote is appended to every tool result (Config.ResultNote).
	resultNote string
	approve    func(context.Context, ToolCall) error // Config.Approve
	tools      []Tool
	session    *Session

	// prunerModel decides checkpoints; nil means the main model does, which
	// is the default and the cheapest: its prefix is already cached.
	prunerModel Model

	// explorers answer explore calls, tried in turn: free models rate-limit
	// and fail often, so one failing hands the question to the next. Empty
	// means the tool is not offered. See ROLES.md.
	explorers   []Model
	exploreNext atomic.Uint32
	// exploreFailed is set when every explorer failed in this request, so
	// nothing steers the deciding model back to explore.
	exploreFailed atomic.Bool
	progressMu    sync.Mutex

	// keptTokens is what the last checkpoint of the current run kept. The
	// next forced checkpoint waits for growth beyond it; a new user message
	// resets it. See WORKING_CONTEXT.md.
	keptTokens int

	// lastRoute is the model route last announced, so a route that holds is
	// not announced again before every request.
	lastRoute string

	// usageMu guards the session's usage totals, which concurrent explore
	// calls add to.
	usageMu sync.Mutex

	// Cancels the currently in-flight chat call; set by chat(), cleared after.
	turnCancel atomic.Pointer[context.CancelFunc]

	// Public event sink; nil discards events.
	onEvent func(ctx context.Context, e Event)

	// Agent's role text, used by Reset to rebuild system message.
	systemPrompt string

	// Caller-supplied tools, preserved by Reset across session wipes.
	customTools []Tool

	// Config.Builtins, kept so Reset rebinds the same allowed tool set.
	builtins []string

	// Config.Nudges: declarative when/say rules for this agent.
	nudges []Nudge

	// How often each nudge spoke in the current request; see sayFor.
	nudgeHits map[int]int
	nudgeMu   sync.Mutex

	// Tools listening to moments, in the order they are told; see setTools.
	hooks []hook
	// The model call or tool batch in progress, for hooks fired inside it.
	callCtx context.Context

	watch  runWatch // expectations for the current run; see expect.go
	misses []string // the ones the last run missed

	// Background-process registry; per-agent so Close/Reset don't affect others.
	shells *BackgroundShells

	// Tool limits resolved at construction; let Reset rebind built-ins without re-reading env.
	limits Limits

	// MCP clients managed by this agent.
	mcpClients []*mcpClient

	// Settings this agent was constructed with, already defaulted.
	settings Settings

	// guardTrips tracks reasoningGuard trips in this session; after 2 trips,
	// adaptiveEffort steps down to "medium" to stop burning credits on repeated
	// cancelled runaway turns.
	guardTrips     int
	adaptiveEffort string

	// Optional model used to name the session from the first user message.
	// nil means deriveTitle's truncation is used instead.
	titleModel Model

	tracer *tracer // nil when nothing is traced

	// Config.MaxIterations; zero means the loop is unbounded.
	maxIterations int

	// One-shot planning note for the next model request, set by the loop when
	// the agent is fetching context one item per round; see gather.go.
	nudge string

	// One-shot note appended as a user message to the next request, for when
	// the last message is the assistant's own answer; see goalTurnNote.
	turnNote  string
	turnStart time.Time // wall-clock start of the current Step
	turnStep  int       // 1-based LLM call count in the current Step
}

// SetModel changes the model this agent talks to.
func (a *Agent) SetModel(m Model) {
	a.model = a.tracer.model(roleMain, m)
	a.noteActivity()
}

// SetPrunerModel changes the model that decides checkpoints. nil hands the
// decision back to the main model.
func (a *Agent) SetPrunerModel(m Model) {
	a.prunerModel = a.tracer.model(rolePruner, m)
}

// SetPruneMode changes when checkpoints fire, mid-session. An invalid mode is
// ignored rather than applied; Load rejects one from a config file outright.
func (a *Agent) SetPruneMode(mode PruneMode) {
	if !mode.Valid() {
		return
	}
	a.settings.Pruner.Mode = mode
}

// SetContextLimit changes the request budget mid-session: 0 means no ceiling,
// a positive number is the ceiling in estimated input tokens. A negative value
// is ignored, as it is in a config file.
//
// The governor reads the limit on every request, so the next one obeys the new
// value with no restart.
func (a *Agent) SetContextLimit(tokens int) {
	if tokens < 0 {
		return
	}
	a.settings.Model.ContextLimit = &tokens
}

// SetExplorerModel changes the model behind the explore tool. nil removes the
// tool. The tool list is part of every request's cached prefix, so this costs
// one cache miss; it is a user action, not something the loop does.
func (a *Agent) SetExplorerModel(m Model) {
	if m == nil {
		a.SetExplorerModels()
		return
	}
	a.SetExplorerModels(m)
}

// SetExplorerModels sets the explorer pool, tried in turn. None removes the
// explore tool.
func (a *Agent) SetExplorerModels(models ...Model) {
	a.explorers = nil
	for _, m := range models {
		if m != nil {
			a.explorers = append(a.explorers, a.tracer.model(roleExplorer, m))
		}
	}
	a.rebindTools()
}

// Interrupt cancels the in-flight chat call, or false if no turn is active.
func (a *Agent) Interrupt() bool {
	cf := a.turnCancel.Load()
	if cf == nil {
		return false
	}
	(*cf)()
	return true
}

func (a *Agent) initSessionMessages() {
	a.session.ensure()
	role, trailing := splitTrailingSection(a.systemPrompt, "\n# Reasoning discipline")
	sys := Msg{Role: "system", Content: buildSystemPrompt(role, a.tools)}
	if info, ok := a.model.(ModelInfo); ok && info.Model() != "" {
		sys.Content += "\n\n" + selfCard(info.Model(), info.AcceptsImages())
	}
	if brief := workspaceBrief(a.session.Dir()); brief != "" {
		sys.Content += "\n\n" + brief
	}
	if trailing != "" {
		sys.Content += "\n\n" + trailing
	}

	// SwitchSession loads the full conversation from disk before calling
	// here; resetting the slice would throw that history away and the model
	// would see a fresh session. Rebuild the leading system message in place
	// and keep everything after it.
	//
	// Reset() calls here after wiping the session itself, so there is no
	// tail to preserve in that case.
	if len(a.session.Messages) == 0 {
		a.session.Messages = []Msg{sys}
		return
	}
	a.session.Messages[0] = sys
}

// splitTrailingSection detaches a final section (e.g. Reasoning discipline)
// from a role prompt so initSessionMessages can pin it at the very end of the
// system message after selfCard and workspaceBrief, where recency attention is
// strongest.
func splitTrailingSection(prompt, header string) (string, string) {
	idx := strings.Index(prompt, header)
	if idx < 0 {
		return prompt, ""
	}
	return strings.TrimRight(prompt[:idx], "\n"), strings.TrimSpace(prompt[idx:])
}

// joinNotes joins the non-empty notes with a blank line.
func joinNotes(notes ...string) string {
	var keep []string
	for _, n := range notes {
		if n != "" {
			keep = append(keep, n)
		}
	}
	return strings.Join(keep, "\n\n")
}
