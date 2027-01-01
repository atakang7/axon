package axon

import (
	"sort"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/datadir"
	"gopkg.in/yaml.v3"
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
	Review  ReviewSettings  `yaml:"review"`
	Brother BrotherSettings `yaml:"-"`

	// Memory is the long-term memory track. See memory_store.go.
	Memory MemorySettings `yaml:"memory"`
	Traces TraceSettings  `yaml:"-"`

	// World is the derived index of projects and episodes. See world.go.
	World WorldSettings `yaml:"world"`

	// Policy is what the deployer allows (models, providers). See policy.go.
	Policy Policy `yaml:"policy"`

	// Records is where each run's Record goes. See internal/records.
	Records SinkConfig `yaml:"records"`

	// Routing holds opaque provider-routing settings forwarded to the active
	// model plug. The runtime does not read its keys.
	Routing map[string]any `yaml:"routing"`

	// Voice configures `axon voice` (STT, assistant router, TTS, and voice budget).
	Voice VoiceSettings `yaml:"voice"`

	// Meter, when set by the embedder, counts and caps every client built
	// from these settings. Not config: see meter.go.
	Meter *Meter `yaml:"-"`

	// ModelPlugs overrides or extends the globally registered model plugs for
	// this Settings instance. Not config: see model_plug.go.
	ModelPlugs []ModelPlug `yaml:"-"`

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

// TraceSettings is what a trace plug is told.
type TraceSettings struct {
	Keep time.Duration // 0: until someone says otherwise
}

// MemorySettings places or turns off the memory track.
type MemorySettings struct {
	Disable bool     `yaml:"disable"`
	Path    string   `yaml:"path"` // default %LOCALAPPDATA%/axon/memory.jsonl
	Use     string   `yaml:"-"`    // the storage.memory plug; default file
	When    []Moment `yaml:"-"`    // when it is told; default: when a request starts
}

// BrotherSettings are the brother tool's own limits, set under tools.brother
// in an agent's axon.yaml. Zero uses the playbook's default.
type BrotherSettings struct {
	Off              bool `yaml:"-"` // drops the tool, wherever it came from
	MaxCalls         int  `yaml:"-"` // calls per request
	VisualMaxCalls   int  `yaml:"-"` // the same, when the work is visual
	DriftEvery       int  `yaml:"-"` // file writes between two looks at the ideal
	DelegateMaxCalls int  `yaml:"-"` // files he writes per request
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

	// Set under tools.judge in an agent's axon.yaml. Zero uses the
	// playbook's default.
	Off            bool     `yaml:"-"` // drops the judge, wherever it came from
	When           []Moment `yaml:"-"` // when unreviewed work is sent back
	MaxCalls       int      `yaml:"-"` // reviews per request
	VisualMaxCalls int      `yaml:"-"` // the same, when the work is visual
	MaxRounds      int      `yaml:"-"` // times one request is sent back
}

// GoalSettings controls the goal contract. Status and the goal block are
// always on; only the turn-end note can be turned off.
type GoalSettings struct {
	// DisableNudges stops the one-time note sent when the agent is about to
	// end a turn with the goal's criteria unproven.
	DisableNudges bool `yaml:"disable_nudges"`
	// When is when an unchecked change is noticed, set under tools.goal.
	When []Moment `yaml:"-"`
}

// ---------------------------------------------------------------------------
// Providers
// ---------------------------------------------------------------------------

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
	// Route is forwarded as a provider routing hint when the endpoint supports
	// it — set it only where it means something.
	Route string `yaml:"route"`

	// Only pins the request to Route so the upstream may not fall back to any
	// other serving provider (the call fails instead).
	Only bool `yaml:"only"`

	// Vision declares whether the model accepts images. Leave it unset when
	// the model plug knows from its catalog; set it for other endpoints.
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

	// Temperature overrides sampling temperature when non-nil.
	Temperature *float64 `yaml:"temperature"`

	// Options holds plug-defined model settings passed through untouched.
	// The runtime never reads or names keys inside Options.
	Options map[string]any `yaml:",inline"`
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
			DataDir: datadir.Default(),
		},

		// Sessions and run records go to the lab ClickHouse unless the config names
		// another sink. A push that fails lands in the local records folder.
		Records: SinkConfig{
			ClickHouse: DefaultRecordsClickHouse,
		},

		Model: ModelConfig{
			MaxTokens:      24576,
			ContextLimit:   ptr(DefaultContextLimit),
			RequestTimeout: Duration(30 * time.Minute),
			IdleTimeout:    Duration(90 * time.Second),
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
				MaxTimeout:   Duration(30 * time.Minute),
				OutputBytes:  32768,
				TailLines:    250,
				MaxTailLines: 1000,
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

	fillString(&r.Session.DataDir, d.Session.DataDir)
	if r.Records.ClickHouse == "" && r.Records.Git == "" && r.Records.Dir == "" {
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

// limits projects the tool section into the flat caps the tools take. Tools
// receive this rather than the whole Settings so none of them can reach the
// provider credentials.
func (t ToolsConfig) limits() Limits {
	return Limits{
		ReadLines:    t.Read.Lines,
		ReadMaxBytes: t.Read.MaxBytes.Int(),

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

// UnmarshalYAML accepts "model: <name>", the coding agent's short form, as
// well as the full block.
func (m *ModelConfig) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		*m = ModelConfig{Name: strings.TrimSpace(node.Value)}
		return nil
	}
	type plain ModelConfig
	return decodeStrict(node, (*plain)(m))
}

// decodeStrict decodes node as the settings decoder would: an unknown key is
// an error, not a setting that silently does nothing.
func decodeStrict(node *yaml.Node, out any) error {
	data, err := yaml.Marshal(node)
	if err != nil {
		return err
	}
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	dec.KnownFields(true)
	return dec.Decode(out)
}
