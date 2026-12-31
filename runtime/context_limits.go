package axon

import (
	"strconv"
)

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
const DefaultContextLimit = 1000000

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
