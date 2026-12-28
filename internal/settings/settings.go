package settings

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/model"
	"github.com/atakang7/axon/v2/internal/records"
	"github.com/atakang7/axon/v2/internal/tools"
)

// settings.go is the whole of axon's configuration: one struct tree that maps
// field-for-field onto axon.yaml.
//
// Before this existed, these values lived in three places — thirteen AXON_*
// environment variables, a dozen constants scattered across the files that
// used them, and a handful of literals inline. None of them were visible from
// the outside, and several could not be reached at all. A library whose
// behaviour depends on state you cannot see or set is not simple, it is just
// quiet.
//
// The rule that decides what belongs here: a value is configuration if
// changing it is an *operational* decision — what it costs, how long it may
// take, how much context it may consume, where state is written. A value stays
// in the code if changing it is a *correctness* decision. That is why file
// permissions, buffer sizes, the binary-content heuristic and every prompt
// axon sends are not in this file and must not be added to it.
//
// Nothing in this package reads this struct from disk. Loading is in load.go,
// and it happens because an embedder asked for it.

// Settings is the parsed contents of axon.yaml.
//
// The zero value is usable: every field left unset falls back to the value in
// DefaultSettings, applied by WithDefaults. That is what lets a config name
// only the two or three things it cares about.
type Settings struct {
	// Providers are the endpoints axon may talk to, keyed by the name an
	// embedder selects them with.
	Providers map[string]Endpoint `yaml:"providers"`

	// Session controls where conversation state is written.
	Session SessionConfig `yaml:"session"`

	// Model shapes each request to the provider.
	Model ModelConfig `yaml:"model"`

	// Retry bounds how hard axon tries when a request fails.
	Retry RetryConfig `yaml:"retry"`

	// Tools caps what a single tool call may cost in time and context.
	Tools ToolsConfig `yaml:"tools"`

	// Pruner tunes checkpoints, when the deciding model chooses what stays
	// in context.
	Pruner PrunerSettings `yaml:"pruner"`

	// Explorer bounds the read-only explore tool.
	Explorer ExplorerSettings `yaml:"explorer"`

	// Goals tunes how the conversation's contract is enforced. See GOALS.md.
	Goals GoalSettings `yaml:"goals"`

	// Review makes the council reviewer a precondition. See review_gate.go.
	Review ReviewSettings `yaml:"review"`

	// Memory is the long-term memory track. See memory_track.go.
	Memory MemorySettings `yaml:"memory"`

	// World is the derived index of projects and episodes. See world.go.
	World WorldSettings `yaml:"world"`

	// Policy is what the deployer allows (models, providers). See policy.go.
	Policy Policy `yaml:"policy"`

	// Records is where each run's Record goes. See sink.go and record.go.
	Records records.Config `yaml:"records"`

	// Routing picks the cheapest provider for the model. See cost_route.go.
	Routing RoutingConfig `yaml:"routing"`

	// Voice configures `axon voice` (STT, assistant router, TTS, and voice budget).
	Voice VoiceSettings `yaml:"voice"`

	// Meter, when set by the embedder, counts and caps every client built
	// from these settings. Not config: see meter.go.
	Meter *model.Spend `yaml:"-"`

	// AgentKeys are the coding agent's choices, kept in this same file so
	// there is one config. The runtime does not act on them.
	AgentKeys `yaml:",inline"`
}

// AgentKeys are read by the coding agent (internal/config), not the runtime.
// They are declared here only so the strict decoder accepts them.
type AgentKeys struct {
	Provider     string         `yaml:"provider"`
	Name         string         `yaml:"name"`
	SystemPrompt string         `yaml:"system_prompt"`
	ContextLimit *int           `yaml:"context_limit"`
	MCPServers   map[string]any `yaml:"mcp_servers"`
}

// RoleModel is the coding agent's model pick for a side role (pruner,
// explorer), kept beside that role's runtime settings. The runtime does not
// act on it.
type RoleModel struct {
	Provider string   `yaml:"provider"`
	Model    string   `yaml:"model"`
	Models   []string `yaml:"models,omitempty"` // retired free pool, still accepted
}

// MemorySettings places or turns off the memory track.
type MemorySettings struct {
	Disable bool   `yaml:"disable"`
	Path    string `yaml:"path"` // default %LOCALAPPDATA%/axon/memory.jsonl
}

// VoiceSettings configures `axon voice` in axon.yaml.
type VoiceSettings struct {
	Hotkey         string  `yaml:"hotkey"`
	Provider       string  `yaml:"provider"`
	STTModel       string  `yaml:"stt_model"`
	AssistantModel string  `yaml:"assistant_model"`
	TTSModel       string  `yaml:"tts_model"`
	VoiceID        string  `yaml:"voice_id"`
	Language       string  `yaml:"language"`
	HUD            *bool   `yaml:"hud"`
	SpeedRanking   *bool   `yaml:"speed_ranking"`
	NotifyOnDone   *bool   `yaml:"notify_on_done"`
	DailyUSD       float64 `yaml:"daily_usd"`
	MaxPerMinute   int     `yaml:"max_per_minute"`
	MaxPerDay      int     `yaml:"max_per_day"`
}

// ReviewSettings controls whether work may go on without a reviewer.
type ReviewSettings struct {
	// Required stops a turn when no reviewer can be reached: no council
	// tool, a failed Probe at turn start, or a council call nobody answered.
	// Work without a reviewer is work nobody judged.
	Required bool `yaml:"required"`
	// Contract names the file (e.g. CONTRACT.md) that declares the goal,
	// quality bar, tech stack, screens and acceptance checks. When set, no
	// other file may be written until the brother has agreed to the current
	// contract, and judges check the end result against it. Decided up
	// front, the expectation can be met; decided on the fly, it drifts.
	Contract string `yaml:"contract"`
	// Probe names a cheap tool called with {} at turn start to prove the
	// reviewer is reachable (for the mentor bridge: council_status).
	Probe string `yaml:"probe"`
}

// GoalSettings controls the goal contract. Status and the goal block are
// always on; only the turn-end note can be turned off.
type GoalSettings struct {
	// DisableNudges stops the one-time note sent when the agent is about to
	// end a turn with the goal's criteria unproven.
	DisableNudges bool `yaml:"disable_nudges"`
}

// ---------------------------------------------------------------------------
// Providers
// ---------------------------------------------------------------------------

// WorldSettings says where the world index looks.
type WorldSettings struct {
	// Roots are directories whose children are projects. Default ~/projects.
	Roots []string `yaml:"roots"`
	// Sessions are extra session directories. The data dir's sessions and
	// each project's .standard-ui/axon/sessions are always read.
	Sessions []string `yaml:"sessions"`
	// Cache is the episode cache file. Default <data dir>/world-cache.json.
	Cache string `yaml:"cache"`
}

// Endpoint is one place to send requests.
//
// axon speaks exactly one protocol: OpenAI-style streaming chat completions at
// {base_url}/v1/chat/completions with a bearer token. Any endpoint that speaks
// it works. There is no per-provider code, and adding a provider that speaks a
// different protocol means implementing the Model interface, not editing this.
type Endpoint struct {
	// BaseURL is the API root. "/v1" is appended when absent. Required.
	BaseURL string `yaml:"base_url"`

	// APIKey is sent as a bearer token. Write it as ${VAR} and it is resolved
	// from the credentials file, so this config carries no secret and can be
	// committed.
	APIKey string `yaml:"api_key"`

	// Models this endpoint may be asked for, keyed by the identifier the
	// provider expects. The value may be empty — it carries per-model options
	// when there are any.
	//
	// axon does not choose between them. Listing is all this does; the
	// embedder pins one or offers the user a choice.
	Models map[string]ModelOptions `yaml:"models"`
}

// ModelOptions are per-model settings for one endpoint.
type ModelOptions struct {
	// Route is forwarded verbatim as the request's "provider" field. This is
	// an OpenRouter routing hint and is ignored by endpoints that do not
	// understand it — set it only where it means something.
	Route string `yaml:"route"`

	// Only pins the request to Route: OpenRouter may not fall back to any
	// other provider (the call fails instead).
	Only bool `yaml:"only"`

	// Vision declares whether the model accepts images. Leave it unset on
	// OpenRouter, whose catalog says; set it for other endpoints.
	Vision *bool `yaml:"vision"`
}

// ModelNames returns this endpoint's models in a stable order, so a picker
// built from them does not reshuffle itself between runs.
func (e Endpoint) ModelNames() []string {
	names := make([]string, 0, len(e.Models))
	for name := range e.Models {
		names = append(names, name)
	}
	sort.Strings(names)

	return names
}

// ---------------------------------------------------------------------------
// Sections
// ---------------------------------------------------------------------------

// SessionConfig decides where conversation state lives.
type SessionConfig struct {
	// DataDir is the root for session files and background-shell logs.
	DataDir string `yaml:"data_dir"`

	// Path pins one session file instead of deriving it from the working
	// directory. Empty means derive, which is what gives each project its own
	// session.
	Path string `yaml:"path"`
}

// ModelConfig shapes the request sent to the provider.
type ModelConfig struct {
	// Name is the coding agent's model ("model: deepseek/deepseek-v3.2" sets
	// only this). The runtime does not act on it.
	Name string `yaml:"name"`

	// MaxTokens caps one reply.
	MaxTokens int `yaml:"max_tokens"`

	// ContextLimit is the estimated input-token ceiling for one request, tool
	// schemas and the system prompt included. Unset takes
	// DefaultContextLimit. Zero means no ceiling at all — the request goes
	// whatever its size — for a model whose window is large and whose price
	// does not care.
	//
	// It is a pointer, alone in this file, because zero is not "unset" here:
	// it is how a user asks for no ceiling. Every other value below treats
	// zero as unset and is filled by WithDefaults.
	ContextLimit *int `yaml:"context_limit"`

	// RequestTimeout bounds a whole streamed response. It is generous
	// because a long agent turn legitimately takes minutes.
	RequestTimeout Duration `yaml:"request_timeout"`

	// IdleTimeout bounds the gap between two chunks, so a provider that goes
	// silent mid-stream fails fast instead of holding the turn until
	// RequestTimeout.
	IdleTimeout Duration `yaml:"idle_timeout"`

	// ReasoningEffort is forwarded as reasoning.effort. Empty omits it.
	ReasoningEffort string `yaml:"reasoning_effort"`

	// ExcludeReasoning asks the provider not to return reasoning tokens.
	ExcludeReasoning bool `yaml:"exclude_reasoning"`

	// WebSearch enables OpenRouter's native web search plugin (plugins: [{id: "web"}]).
	WebSearch bool `yaml:"web_search"`

	// Verbosity forwards OpenRouter's verbosity tier ("low", "medium", "high", "max").
	Verbosity string `yaml:"verbosity"`

	// Temperature overrides sampling temperature when non-nil.
	Temperature *float64 `yaml:"temperature"`

	// ProviderSort prioritizes OpenRouter providers by "price", "throughput", or "latency".
	ProviderSort string `yaml:"provider_sort"`

	// ProviderZDR restricts OpenRouter routing to Zero Data Retention endpoints.
	ProviderZDR bool `yaml:"provider_zdr"`

	// MiddleOut enables OpenRouter's middle-out context compression transform.
	MiddleOut bool `yaml:"middle_out"`
}

// RetryConfig bounds how hard axon tries.
type RetryConfig struct {
	// MaxAttempts includes the first try. One means never retry.
	MaxAttempts int `yaml:"max_attempts"`

	// BackoffCap ceilings the exponential wait between attempts.
	BackoffCap Duration `yaml:"backoff_cap"`

	// OnStatus lists the HTTP status codes worth retrying. Network errors
	// and truncated streams are always retried and are not listed here.
	OnStatus []int `yaml:"on_status"`
}

// Retryable reports whether a status code is one this policy retries.
func (r RetryConfig) Retryable(status int) bool {
	for _, code := range r.OnStatus {
		if code == status {
			return true
		}
	}

	return false
}

// ToolsConfig caps what one tool call may cost.
//
// Every value here bounds how many tokens a single call can push into the
// model's context, or how long it can hold a turn. They are the only defence
// against one bad tool call costing a fortune.
type ToolsConfig struct {
	Read       ReadConfig       `yaml:"read"`
	Exec       ExecConfig       `yaml:"exec"`
	BashOutput BashOutputConfig `yaml:"bash_output"`
	Search     SearchConfig     `yaml:"search"`
}

type ReadConfig struct {
	// Lines is how many lines a slice read returns by default.
	Lines int `yaml:"lines"`

	// MaxBytes caps a full read, so a huge log is refused rather than loaded
	// into memory and split line-by-line straight into context.
	MaxBytes Bytes `yaml:"max_bytes"`
}

type ExecConfig struct {
	// Timeout is the default for a foreground command.
	Timeout Duration `yaml:"timeout"`

	// MaxTimeout ceilings whatever timeout the model asks for. Without it one
	// tool call could hold the turn for hours.
	MaxTimeout Duration `yaml:"max_timeout"`

	// OutputBytes caps one command's captured output.
	OutputBytes Bytes `yaml:"output_bytes"`

	// TailLines is the default number of trailing lines kept when output
	// exceeds the cap.
	TailLines int `yaml:"tail_lines"`

	// MaxTailLines ceilings the tail the model may request.
	MaxTailLines int `yaml:"max_tail_lines"`

	// KillGrace is how long a killed command gets to release its output pipe
	// before axon stops waiting for it.
	KillGrace Duration `yaml:"kill_grace"`
}

type BashOutputConfig struct {
	// MaxBytes caps one poll of a background shell, so a noisy server cannot
	// dump megabytes into context per read.
	MaxBytes Bytes `yaml:"max_bytes"`
}

type SearchConfig struct {
	// Timeout bounds a single ripgrep invocation.
	Timeout Duration `yaml:"timeout"`

	// MaxMatches caps how many matches one search returns.
	MaxMatches int `yaml:"max_matches"`

	// OutputBytes caps the total size of a search result.
	OutputBytes Bytes `yaml:"output_bytes"`
}

// PruneMode is how early checkpoints fire: the context size at which the
// deciding model is asked to choose what stays. It sets a size, not a
// judgement bar; what the model keeps is always its own call.
type PruneMode string

const (
	// PruneLow checkpoints at 48K tokens.
	PruneLow PruneMode = "low"

	// PruneModerate checkpoints at 32K tokens. The default.
	PruneModerate PruneMode = "moderate"

	// PruneExtreme checkpoints at 20K tokens.
	PruneExtreme PruneMode = "extreme"
)

// PruneModes lists the valid modes, for validation and error messages.
var PruneModes = []PruneMode{PruneLow, PruneModerate, PruneExtreme}

// Valid reports whether m is a known mode.
func (m PruneMode) Valid() bool {
	for _, known := range PruneModes {
		if m == known {
			return true
		}
	}
	return false
}

// PrunerSettings tunes checkpoints: when the deciding model is asked what
// stays in context. See WORKING_CONTEXT.md.
type PrunerSettings struct {
	RoleModel `yaml:",inline"`

	// Mode sets the checkpoint trigger. See PruneMode. The zero value takes
	// PruneModerate.
	Mode PruneMode `yaml:"mode"`

	// TriggerTokens overrides Mode's trigger: the estimated context size at
	// which a checkpoint is forced before the next request.
	TriggerTokens int `yaml:"trigger_tokens"`

	// GrowthTokens is how far the context must grow beyond what the last
	// checkpoint kept before another one is forced in the same run. It is
	// what lets a large working set stay without a checkpoint every request.
	GrowthTokens int `yaml:"growth_tokens"`

	// MaxTokens caps the checkpoint reply. It covers reasoning as well as the
	// tool call, since providers bill both against it.
	MaxTokens int `yaml:"max_tokens"`

	// Timeout bounds one checkpoint request.
	Timeout Duration `yaml:"timeout"`

	// KeepRuns is how many finished runs stay unfolded; older ones fold to
	// run cards. Zero follows Mode: low 6, moderate 3, extreme 1.
	KeepRuns int `yaml:"keep_runs"`

	// Semantic, Categories, WindowBlocks and FloorTokens configured the free
	// model reviewers removed in v2.7. They are still accepted so existing
	// config files load, and ignored.
	Semantic     bool `yaml:"semantic"`
	Categories   bool `yaml:"categories"`
	WindowBlocks int  `yaml:"window_blocks"`
	FloorTokens  int  `yaml:"floor_tokens"`
}

// ContextWindow is the windowBlocks argument the agent passes to
// ContextMessages: -1, the full working view. Age-based masking was a cheap
// rule deciding relevance; checkpoints decide instead.
func (s PrunerSettings) ContextWindow() int {
	return -1
}

// DefaultContextLimit is the request budget a config that sets nothing gets:
// the historical hard limit, so an existing setup behaves as it always did.
const DefaultContextLimit = model.DefaultContextLimit

// Limit resolves ContextLimit into the number the runtime uses. Unset is
// DefaultContextLimit and zero is unlimited, which is why the field is a
// pointer and this is the only place that decides.
func (m ModelConfig) Limit() ModelLimit {
	if m.ContextLimit == nil {
		return ModelLimit{Tokens: DefaultContextLimit}
	}
	return ResolveContextLimit(*m.ContextLimit)
}

// ModelLimit is a resolved request budget: a ceiling in estimated tokens, or
// no ceiling at all. Its zero value is DefaultContextLimit, so a value nobody
// set behaves exactly as axon always has.
type ModelLimit struct {
	// Tokens is the ceiling. Zero (with Unlimited false) means
	// DefaultContextLimit.
	Tokens int

	// Unlimited sends every request whole, however large.
	Unlimited bool
}

// Resolved is the ceiling in tokens, or 0 when there is none.
func (l ModelLimit) Resolved() int {
	if l.Unlimited {
		return 0
	}
	if l.Tokens <= 0 {
		return DefaultContextLimit
	}
	return l.Tokens
}

// Allows reports whether a request of n estimated tokens may be sent.
func (l ModelLimit) Allows(n int) bool {
	return l.Unlimited || n <= l.Resolved()
}

// String is how the limit reads in an event or an error.
func (l ModelLimit) String() string {
	if l.Unlimited {
		return "unlimited"
	}
	return strconv.Itoa(l.Resolved())
}

// ResolveContextLimit turns a configured number into a ModelLimit: 0 is
// unlimited, a positive number is that ceiling, and a negative one — a typo,
// not a third state — falls back to the default rather than to a behaviour
// nobody asked for.
func ResolveContextLimit(n int) ModelLimit {
	switch {
	case n == 0:
		return ModelLimit{Unlimited: true}
	case n < 0:
		return ModelLimit{Tokens: DefaultContextLimit}
	}
	return ModelLimit{Tokens: n}
}

// The trigger as a share of the context limit, in tenths of a percent, so the
// defaults keep the sizes axon has always used at a 1M limit: 32000 moderate,
// 48000 low, 20000 extreme.
const (
	triggerShareModerate = 32
	triggerShareLow      = 48
	triggerShareExtreme  = 20
)

// Trigger is the context size, in estimated tokens, that forces a checkpoint,
// given the configured context limit. Expressing it as a share of the limit
// rather than a fixed size is the point: the trigger is the size the context
// is actually held to, so raising or lowering model.context_limit must move
// it. A fixed 32K under a 1M limit would checkpoint a context that has barely
// started, and a session told to keep no ceiling would still be compacted.
//
// Zero means no trigger: an unlimited limit asks for the context to be kept
// whole. TriggerTokens overrides all of this.
func (s PrunerSettings) Trigger(limit ModelLimit) int {
	if s.TriggerTokens > 0 {
		return s.TriggerTokens
	}
	if limit.Unlimited {
		// No ceiling was asked for, so no size follows from it. The caller
		// that does hold a size (an application's own default, say) supplies
		// one; Trigger(ResolveContextLimit(0)) alone means "no trigger".
		return 0
	}
	share := triggerShareModerate
	switch s.Mode {
	case PruneLow:
		share = triggerShareLow
	case PruneExtreme:
		share = triggerShareExtreme
	}
	return limit.Resolved() * share / 1000
}

// SafeTrigger is Trigger, but never 0 under a ceiling: a limit small enough
// that its share rounds away must still checkpoint at 1 token rather than
// dividing to 0, which would read as "no trigger".
func (s PrunerSettings) SafeTrigger(limit ModelLimit) int {
	if t := s.Trigger(limit); t > 0 || limit.Unlimited || limit.Resolved() <= 0 {
		return t
	}
	return 1
}

// ExplorerSettings bounds one explore call. See WORKING_CONTEXT.md.
type ExplorerSettings struct {
	RoleModel `yaml:",inline"`

	// MaxRounds caps the explorer's model requests before it must report.
	MaxRounds int `yaml:"max_rounds"`

	// MaxTokens caps one explorer reply, reasoning included.
	MaxTokens int `yaml:"max_tokens"`

	// Timeout bounds the whole exploration.
	Timeout Duration `yaml:"timeout"`

	// NoScout turns off the scout: the explorer looking into each new
	// request before the main model starts. See ROLES.md.
	NoScout bool `yaml:"no_scout"`
}

// ---------------------------------------------------------------------------
// Defaults
// ---------------------------------------------------------------------------

// DefaultSettings returns the settings axon uses when a config names nothing.
//
// These are the values that were previously compiled in or read from the
// environment, unchanged, so adopting a config file does not change how an
// existing agent behaves. Every one is deliberately conservative: they bound
// cost, and the failure mode of a cap that is too low is an inconvenience
// while the failure mode of one that is too high is a bill.
func DefaultSettings() Settings {
	return Settings{
		Session: SessionConfig{
			DataDir: defaultDataDir(),
		},

		// Sessions and run records go to the lab ClickHouse unless the config names
		// another sink, or AXON_RECORDS does. A push that fails lands in the local
		// records folder.
		Routing: RoutingConfig{MaxCallUSD: 0.002},
		Records: records.Default(String("AXON_RECORDS")),

		Model: ModelConfig{
			MaxTokens:      model.DefaultMaxTokens,
			ContextLimit:   ptr(DefaultContextLimit),
			RequestTimeout: Duration(model.DefaultRequestTimeout),
			IdleTimeout:    Duration(model.DefaultIdleTimeout),
		},

		Retry: RetryConfig{
			// One try and ten retries, waiting 5s, 10s, 20s, 40s, then 60s.
			MaxAttempts: 11,
			BackoffCap:  Duration(time.Minute),
			OnStatus:    []int{429, 500, 502, 503, 504},
		},

		Tools: ToolsConfig{
			Read: ReadConfig{
				Lines:    500,
				MaxBytes: 2 << 20,
			},
			Exec: ExecConfig{
				Timeout:      Duration(2 * time.Minute),
				MaxTimeout:   Duration(10 * time.Minute),
				OutputBytes:  12000,
				TailLines:    80,
				MaxTailLines: 500,
				KillGrace:    Duration(2 * time.Second),
			},
			BashOutput: BashOutputConfig{
				MaxBytes: 32 << 10,
			},
			Search: SearchConfig{
				Timeout:     Duration(30 * time.Second),
				MaxMatches:  100,
				OutputBytes: 12000,
			},
		},

		Pruner: PrunerSettings{
			Mode:         PruneModerate,
			GrowthTokens: 12000,
			MaxTokens:    16000,
			Timeout:      Duration(5 * time.Minute),
		},

		Explorer: ExplorerSettings{
			MaxRounds: 16,
			MaxTokens: 8000,
			Timeout:   Duration(10 * time.Minute),
		},
	}
}

// WithDefaults fills every unset field from DefaultSettings and returns the
// result.
//
// This is the load-bearing half of "the zero value is usable". A YAML file
// that sets `tools.read.lines` and nothing else decodes into a struct where
// every other number is zero — and a zero read limit is not "unlimited", it is
// an agent that returns nothing. Every scalar therefore means "unset" at zero
// and is replaced here.
//
// The consequence, which is worth stating because it is the one real
// limitation of this design: a value cannot be deliberately set to zero. No
// field in this config has a meaningful zero, so nothing is lost — except
// model.context_limit, whose zero means "no limit", which is why that one
// field is a pointer and filled by fillIntPtr instead.
func (r Settings) WithDefaults() Settings {
	d := DefaultSettings()
	r = r.copied()

	fillString(&r.Session.DataDir, d.Session.DataDir)
	if r.Routing.MaxCallUSD <= 0 {
		r.Routing.MaxCallUSD = d.Routing.MaxCallUSD
	}
	if r.Records.Git == "" && r.Records.Dir == "" && r.Records.ClickHouse == "" {
		r.Records = d.Records
	}

	fillInt(&r.Model.MaxTokens, d.Model.MaxTokens)
	fillIntPtr(&r.Model.ContextLimit, d.Model.ContextLimit)
	fillDuration(&r.Model.RequestTimeout, d.Model.RequestTimeout)
	fillDuration(&r.Model.IdleTimeout, d.Model.IdleTimeout)

	fillInt(&r.Retry.MaxAttempts, d.Retry.MaxAttempts)
	fillDuration(&r.Retry.BackoffCap, d.Retry.BackoffCap)
	if len(r.Retry.OnStatus) == 0 {
		r.Retry.OnStatus = d.Retry.OnStatus
	}

	fillInt(&r.Tools.Read.Lines, d.Tools.Read.Lines)
	fillBytes(&r.Tools.Read.MaxBytes, d.Tools.Read.MaxBytes)

	fillDuration(&r.Tools.Exec.Timeout, d.Tools.Exec.Timeout)
	fillDuration(&r.Tools.Exec.MaxTimeout, d.Tools.Exec.MaxTimeout)
	fillBytes(&r.Tools.Exec.OutputBytes, d.Tools.Exec.OutputBytes)
	fillInt(&r.Tools.Exec.TailLines, d.Tools.Exec.TailLines)
	fillInt(&r.Tools.Exec.MaxTailLines, d.Tools.Exec.MaxTailLines)
	fillDuration(&r.Tools.Exec.KillGrace, d.Tools.Exec.KillGrace)

	fillBytes(&r.Tools.BashOutput.MaxBytes, d.Tools.BashOutput.MaxBytes)

	fillDuration(&r.Tools.Search.Timeout, d.Tools.Search.Timeout)
	fillInt(&r.Tools.Search.MaxMatches, d.Tools.Search.MaxMatches)
	fillBytes(&r.Tools.Search.OutputBytes, d.Tools.Search.OutputBytes)

	if r.Pruner.Mode == "" {
		r.Pruner.Mode = d.Pruner.Mode
	}
	fillInt(&r.Pruner.GrowthTokens, d.Pruner.GrowthTokens)
	fillInt(&r.Pruner.MaxTokens, d.Pruner.MaxTokens)
	fillDuration(&r.Pruner.Timeout, d.Pruner.Timeout)

	fillInt(&r.Explorer.MaxRounds, d.Explorer.MaxRounds)
	fillInt(&r.Explorer.MaxTokens, d.Explorer.MaxTokens)
	fillDuration(&r.Explorer.Timeout, d.Explorer.Timeout)

	return r
}

func fillString(dst *string, fallback string) {
	if *dst == "" {
		*dst = fallback
	}
}

func fillInt(dst *int, fallback int) {
	if *dst <= 0 {
		*dst = fallback
	}
}

// fillIntPtr is fillInt for a field whose zero is meaningful: it fills only a
// nil pointer, never a number the user wrote. A negative value is left for
// validate to reject: replacing it with the default would leave the user
// believing they had set a limit they had not.
func fillIntPtr(dst **int, fallback *int) {
	if *dst == nil {
		*dst = fallback
	}
}

// ptr returns a pointer to v, for the settings whose default is a literal.
func ptr[T any](v T) *T { return &v }

func fillDuration(dst *Duration, fallback Duration) {
	if *dst <= 0 {
		*dst = fallback
	}
}

func fillBytes(dst *Bytes, fallback Bytes) {
	if *dst <= 0 {
		*dst = fallback
	}
}

// ---------------------------------------------------------------------------
// Using a Settings
// ---------------------------------------------------------------------------

// Provider resolves one endpoint and model into the value the client takes.
//
// It is the only place that turns configuration into a request target, so an
// unknown endpoint or model is caught here with a message naming what was
// available, rather than surfacing later as a 404 from a provider.
func (r Settings) Provider(endpoint, name string) (model.Provider, error) {
	e, ok := r.Providers[endpoint]
	if !ok {
		return model.Provider{}, fmt.Errorf("%w: no provider %q in the config (have: %s)",
			ErrUnknownProvider, endpoint, join(r.ProviderNames()))
	}

	if e.BaseURL == "" {
		return model.Provider{}, fmt.Errorf("%w: provider %q has no base_url", ErrInvalidConfig, endpoint)
	}

	if name == "" {
		return model.Provider{}, fmt.Errorf("%w: no model named for provider %q (have: %s)",
			ErrUnknownModel, endpoint, join(e.ModelNames()))
	}

	opts, ok := e.Models[name]
	// OpenRouter's own catalog is the list of valid models there; the config
	// does not have to repeat it for a model to be selectable.
	if !ok && !isOpenRouter(e.BaseURL) {
		return model.Provider{}, fmt.Errorf("%w: provider %q has no model %q (have: %s)",
			ErrUnknownModel, endpoint, name, join(e.ModelNames()))
	}

	p := model.Provider{
		Name:    endpoint,
		BaseURL: e.BaseURL,
		Model:   name,
		APIKey:  e.APIKey,
		Vision:  opts.Vision,
	}

	if r.Policy.Active() {
		if err := r.Policy.Check(name, opts.Route); err != nil {
			return model.Provider{}, err
		}
		if len(r.Policy.Providers) > 0 && !opts.Only {
			return model.Provider{}, fmt.Errorf("%w: route %q must be pinned (only: true)", ErrPolicy, opts.Route)
		}
	}

	if opts.Route != "" {
		p.Extra = routeJSON(opts.Route, opts.Only)
	}

	return p, nil
}

func isOpenRouter(baseURL string) bool {
	u, err := url.Parse(baseURL)
	return err == nil && strings.EqualFold(u.Hostname(), "openrouter.ai")
}

// WithRoute returns settings in which model on endpoint is routed to an
// OpenRouter provider first (route is a provider slug or tag such as
// "wafer/us"), falling back to others when it is unavailable. An empty route
// clears the preference. The receiver is not modified.
func (r Settings) WithRoute(endpoint, model, route string) Settings {
	e, ok := r.Providers[endpoint]
	if !ok {
		return r
	}
	r = r.copied()
	if e = r.Providers[endpoint]; e.Models == nil {
		e.Models = map[string]ModelOptions{}
	}
	opts := e.Models[model]
	opts.Route = route
	e.Models[model] = opts
	r.Providers[endpoint] = e
	return r
}

// copied is the same settings, sharing nothing that can be written to, so what
// one user changes no other sees.
func (r Settings) copied() Settings {
	r.Providers = maps.Clone(r.Providers)
	for name, e := range r.Providers {
		e.Models = maps.Clone(e.Models)
		r.Providers[name] = e
	}
	if l := r.Model.ContextLimit; l != nil {
		r.Model.ContextLimit = new(*l)
	}
	r.Retry.OnStatus = slices.Clone(r.Retry.OnStatus)
	return r
}

// ProviderNames returns the configured endpoints in a stable order.
func (r Settings) ProviderNames() []string {
	names := make([]string, 0, len(r.Providers))
	for name := range r.Providers {
		names = append(names, name)
	}
	sort.Strings(names)

	return names
}

// NewClient builds the model client for one endpoint and model, with this
// these settings' request options already applied.
//
// This is the one call an embedder needs: config in, working Model out.
func (r Settings) NewClient(endpoint, name string) (model.Model, error) {
	c, err := r.newClient(endpoint, name)
	if err != nil {
		return nil, err
	}
	return r.Meter.Wrap(c), nil
}

// NewFreeFirstClient is NewClient that tries the exact model's :free sibling
// first; see model.FreeFirst. This is opt-in; NewClient and free-only pruners
// stay unchanged.
func (s Settings) NewFreeFirstClient(endpoint, name string) (model.Model, error) {
	paid, err := s.newClient(endpoint, name)
	if err != nil {
		return nil, err
	}
	if s.Policy.Active() { // a :free sibling is another model; the policy decides models
		return s.Meter.Wrap(paid), nil
	}
	return s.Meter.Wrap(model.FreeFirst(paid)), nil
}

// RoutingConfig steers which provider serves an OpenRouter model.
type RoutingConfig struct {
	// MaxCallUSD is the price a call is expected to stay under. The router
	// still picks the cheapest provider above it, and says so.
	MaxCallUSD float64 `yaml:"max_call_usd"`

	// Off leaves provider choice to OpenRouter.
	Off bool `yaml:"off"`
}

func (r Settings) newClient(endpoint, name string) (*model.Client, error) {
	p, err := r.Provider(endpoint, name)
	if err != nil {
		return nil, err
	}

	settings := r.WithDefaults()
	limit := settings.Model.Limit()

	c, err := model.NewClient(model.ClientConfig{
		Provider:         p,
		MaxTokens:        settings.Model.MaxTokens,
		ContextLimit:     limit.Resolved(),
		Unlimited:        limit.Unlimited,
		ReasoningEffort:  settings.Model.ReasoningEffort,
		ExcludeReasoning: settings.Model.ExcludeReasoning,
		WebSearch:        settings.Model.WebSearch,
		Verbosity:        settings.Model.Verbosity,
		Temperature:      settings.Model.Temperature,
		ProviderSort:     settings.Model.ProviderSort,
		ProviderZDR:      settings.Model.ProviderZDR,
		MiddleOut:        settings.Model.MiddleOut,
		RequestTimeout:   settings.Model.RequestTimeout.Std(),
		IdleTimeout:      settings.Model.IdleTimeout.Std(),
	})
	if err == nil && !settings.Routing.Off && !settings.Policy.Active() {
		c.RouteByCost(settings.Routing.MaxCallUSD)
	}
	return c, err
}

// Limits projects the tool section into the flat caps the tools take. Tools
// receive this rather than the whole Settings so none of them can reach the
// provider credentials.
func (t ToolsConfig) Limits() tools.Limits {
	return tools.Limits{
		ExecTimeout:      t.Exec.Timeout.Std(),
		ExecMaxTimeout:   t.Exec.MaxTimeout.Std(),
		ExecOutputBytes:  t.Exec.OutputBytes.Int(),
		ExecTailLines:    t.Exec.TailLines,
		ExecMaxTailLines: t.Exec.MaxTailLines,
		ExecKillGrace:    t.Exec.KillGrace.Std(),

		BashOutputMaxBytes: t.BashOutput.MaxBytes.Int(),

		SearchTimeout:     t.Search.Timeout.Std(),
		SearchMaxMatches:  t.Search.MaxMatches,
		SearchOutputBytes: t.Search.OutputBytes.Int(),
	}
}

// routeJSON encodes an OpenRouter routing hint as the request's "provider"
// field.
func routeJSON(route string, only bool) []byte {
	var hint struct {
		Only  []string `json:"only,omitempty"`
		Order []string `json:"order,omitempty"`
		Else  bool     `json:"allow_fallbacks"`
	}
	if only {
		hint.Only = []string{route}
	} else {
		hint.Order, hint.Else = []string{route}, true
	}
	out, _ := json.Marshal(hint)
	return out
}

func join(names []string) string {
	if len(names) == 0 {
		return "none configured"
	}

	out := ""
	for i, n := range names {
		if i > 0 {
			out += ", "
		}
		out += n
	}

	return out
}
