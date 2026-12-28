package axon

import (
	"github.com/atakang7/axon/v2/internal/model"
	"github.com/atakang7/axon/v2/internal/settings"
	"github.com/atakang7/axon/v2/internal/tools"
)

// What the user chose is a part of its own (internal/settings). These are its
// words, for everyone who builds with axon.
type (
	Settings         = settings.Settings
	AgentKeys        = settings.AgentKeys
	RoleModel        = settings.RoleModel
	MemorySettings   = settings.MemorySettings
	VoiceSettings    = settings.VoiceSettings
	ReviewSettings   = settings.ReviewSettings
	GoalSettings     = settings.GoalSettings
	WorldSettings    = settings.WorldSettings
	ExplorerSettings = settings.ExplorerSettings
	PrunerSettings   = settings.PrunerSettings
	PruneMode        = settings.PruneMode
	Endpoint         = settings.Endpoint
	ModelOptions     = settings.ModelOptions
	ModelConfig      = settings.ModelConfig
	ModelLimit       = settings.ModelLimit
	RoutingConfig    = settings.RoutingConfig
	RetryConfig      = settings.RetryConfig
	SessionConfig    = settings.SessionConfig
	ToolsConfig      = settings.ToolsConfig
	ReadConfig       = settings.ReadConfig
	ExecConfig       = settings.ExecConfig
	BashOutputConfig = settings.BashOutputConfig
	SearchConfig     = settings.SearchConfig
	Policy           = settings.Policy
	Budget           = settings.Budget
	Duration         = settings.Duration
	Bytes            = settings.Bytes
	Limits           = tools.Limits
	Meter            = model.Spend
)

const (
	PruneLow            = settings.PruneLow
	PruneModerate       = settings.PruneModerate
	PruneExtreme        = settings.PruneExtreme
	DefaultContextLimit = settings.DefaultContextLimit
	DocsURL             = settings.DocsURL
)

// PruneModes are the ways to choose what stays in the talk.
var PruneModes = settings.PruneModes

// What can be wrong with a choice; check with errors.Is.
var (
	ErrMissingConfig   = settings.ErrMissingConfig
	ErrMissingEnv      = settings.ErrMissingEnv
	ErrInvalidConfig   = settings.ErrInvalidConfig
	ErrUnknownProvider = settings.ErrUnknownProvider
	ErrUnknownModel    = settings.ErrUnknownModel
	ErrPolicy          = settings.ErrPolicy
	ErrBudget          = model.ErrBudget
)

// Load reads the settings and the keys from where they are kept.
func Load() (Settings, error) { return settings.Load() }

// LoadFrom reads them from the two files named.
func LoadFrom(configPath, envPath string) (Settings, error) {
	return settings.LoadFrom(configPath, envPath)
}

// ConfigPath is the settings file; EnvPath the file with the keys.
func ConfigPath() string { return settings.ConfigPath() }
func EnvPath() string    { return settings.EnvPath() }

// Secret is a value from the file with the keys, else from the environment;
// SaveSecret keeps one in the file at path.
func Secret(name string) string { return settings.Secret(name) }
func SaveSecret(path, name, value string) error {
	return settings.SaveSecret(path, name, value)
}

// SessionPath is the talk file of the current folder.
func SessionPath() string { return settings.SessionPath() }

// DefaultSettings are the settings of someone who chose nothing.
func DefaultSettings() Settings { return settings.DefaultSettings() }

// DefaultLimits are the tools' limits of someone who chose nothing.
func DefaultLimits() Limits { return settings.DefaultLimits() }

// ResolveContextLimit reads a written context limit.
func ResolveContextLimit(n int) ModelLimit { return settings.ResolveContextLimit(n) }

// String is an environment variable without the spaces around it.
func String(key string) string { return settings.String(key) }

// NewMeter starts a meter with what was already spent today.
func NewMeter(limit, prior float64) *Meter { return model.NewSpend(limit, prior) }

// DataDir is axon's data directory for these settings (sessions live under it).
func DataDir(s Settings) string { return s.Session.Root() }
