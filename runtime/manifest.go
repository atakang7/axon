package axon

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// ErrInvalidManifest is returned when an axon.yaml agent manifest contains an
// unknown field, tool, plug, or malformed value.
var ErrInvalidManifest = errors.New("axon: invalid manifest")

// Manifest is the parsed, validated definition of one agent (axon.yaml).
type Manifest struct {
	Kind         string
	Name         string
	Version      int
	Instructions string
	Model        ManifestModel
	Tools        []ManifestTool
	Nudges       []Nudge
	MCPServers   []MCPServer
	Storage      ManifestStorage
	Sandbox      *ManifestSandbox
	Pruner       *ManifestPruner
	Explorer     *ManifestExplorer
	Limits       ManifestLimits
	Retry        *RetryConfig
	BaseDir      string
	Source       string
	Files        []string // the files on disk it was read from: Source, and its instructions
}

// ManifestModel describes the model plug, model ID, and plug options for an agent.
type ManifestModel struct {
	Use              string
	UseLine          int
	Model            string
	ModelLine        int
	MaxTokens        int
	ContextLimit     *int
	RequestTimeout   Duration
	IdleTimeout      Duration
	ReasoningEffort  string
	ExcludeReasoning bool
	Temperature      *float64
	Route            string
	Only             bool
	Vision           *bool
	Options          map[string]any
	OptionLines      map[string]int
}

// ManifestTool is one tool declared in an agent manifest's tools: map.
// Listed means allowed; Enabled is false when explicitly set to off/false/no.
type ManifestTool struct {
	Name        string
	Enabled     bool
	Line        int
	Options     map[string]any
	OptionLines map[string]int
}

// ManifestStorage holds storage plug settings declared in axon.yaml.
type ManifestStorage struct {
	Sessions ManifestSessionStorage
	Memory   ManifestMemoryStorage
	Traces   ManifestTraceStorage
}

// ManifestTraceStorage selects where what the agent did is kept (default:
// nowhere), and for how long (0: until someone says otherwise).
type ManifestTraceStorage struct {
	Use     string
	UseLine int
	Keep    time.Duration
}

// ManifestMemoryStorage selects where the memory tool keeps what it knows
// (default: file).
type ManifestMemoryStorage struct {
	Use     string
	UseLine int
}

// ManifestSessionStorage selects where an agent's sessions live (default: ram).
type ManifestSessionStorage struct {
	Use     string
	UseLine int
	DataDir string
	Path    string
}

// ManifestSandbox declares the room switches for an agent's tools.
type ManifestSandbox struct {
	Internet *bool
	Folders  map[string]string
	Outside  bool
	Copy     bool
	Screen   bool
	Time     Duration
}

// InternetAllowed reports whether outbound internet is enabled (default true).
func (s *ManifestSandbox) InternetAllowed() bool {
	if s == nil || s.Internet == nil {
		return true
	}
	return *s.Internet
}

// ManifestPruner configures checkpointing for an agent.
type ManifestPruner struct {
	Provider      string
	Model         string
	Mode          PruneMode
	TriggerTokens int
	GrowthTokens  int
	MaxTokens     int
	Timeout       Duration
}

// ManifestExplorer configures the read-only explorer role for an agent.
type ManifestExplorer struct {
	Provider  string
	Model     string
	Models    []string
	MaxRounds int
	MaxTokens int
	Timeout   Duration
}

// ManifestLimits bounds loop execution for an agent.
type ManifestLimits struct {
	MaxIterations int
}

// ManifestOptions supplies host runtime dependencies when starting an agent
// from a Manifest.
type ManifestOptions struct {
	Settings   Settings
	Model      Model
	Pruner     Model
	Explorers  []Model
	TitleModel Model
	// Version is the host's, for the traces.
	Version string
	Session *Session
	// Fresh says the saved session will not be gone on with.
	Fresh         bool
	Cwd           string
	OnEvent       func(ctx context.Context, e Event)
	OnActivity    func(Activity)
	ResultNote    string
	MaxIterations int
	MCPServers    []MCPServer
	// ToolBundles maps manifest tool names (e.g. "devices") to host-supplied
	// tools. Presence in the map marks the name as known; the tools are only
	// attached when the manifest lists that name as enabled.
	ToolBundles map[string][]Tool
	// ExtraTools are appended unconditionally by the host (e.g. dynamic MCP or
	// embedder-injected tools).
	ExtraTools []Tool
	// ExtraNudges are appended after the manifest's nudges when supplied by host.
	ExtraNudges []Nudge
	// Approve, when set, is asked before every tool call; see Config.
	Approve func(ctx context.Context, tc ToolCall) error
	// Runner, when set, is the place the tools work in.
	Runner CommandRunner
}

// HasTool reports whether tool name is explicitly listed and enabled in m.
func (m *Manifest) HasTool(name string) bool {
	if m == nil {
		return false
	}
	for _, t := range m.Tools {
		if t.Enabled && t.Name == name {
			return true
		}
	}
	return false
}

// EnabledTools returns the names of all enabled tools in declaration order.
func (m *Manifest) EnabledTools() []string {
	if m == nil {
		return nil
	}
	var out []string
	for _, t := range m.Tools {
		if t.Enabled {
			out = append(out, t.Name)
		}
	}
	return out
}

// LoadManifest reads and parses an axon.yaml agent manifest from disk.
func LoadManifest(filePath string) (*Manifest, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(filePath)
	if err != nil {
		abs = filePath
	}
	return ParseManifest(data, filePath, nil, filepath.Dir(abs))
}

// LoadManifestFS reads and parses an axon.yaml agent manifest from an fs.FS
// (such as an embedded filesystem). Relative instructions paths resolve inside
// fsys relative to filePath's directory.
func LoadManifestFS(fsys fs.FS, filePath string) (*Manifest, error) {
	data, err := fs.ReadFile(fsys, filePath)
	if err != nil {
		return nil, err
	}
	return ParseManifest(data, filePath, fsys, path.Dir(filePath))
}

// IsAgentManifestBytes reports whether YAML bytes look like an agent manifest
// (rather than a legacy user settings file).
func IsAgentManifestBytes(data []byte) bool {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return false
	}
	m := manifestRootMap(&doc)
	if m == nil {
		return false
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		switch m.Content[i].Value {
		case "kind", "instructions", "storage":
			return true
		case "tools":
			// User settings has tools.read/exec/bash_output/search maps with limits,
			// whereas an agent manifest has kind/instructions or empty/bool tool values.
			val := m.Content[i+1]
			if val.Kind == yaml.MappingNode {
				for j := 0; j+1 < len(val.Content); j += 2 {
					v := val.Content[j+1]
					if v.Kind == yaml.ScalarNode {
						return true
					}
				}
			}
		}
	}
	return false
}

// ParseManifest parses and structurally validates an axon.yaml agent manifest,
// reporting exact line numbers for any unknown field or invalid value.
func ParseManifest(data []byte, source string, fsys fs.FS, baseDir string) (*Manifest, error) {
	if source == "" {
		source = "axon.yaml"
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrInvalidManifest, source, err)
	}
	root := manifestRootMap(&doc)
	if root == nil {
		return nil, fmt.Errorf("%w: %s: line 1: expected a YAML mapping", ErrInvalidManifest, source)
	}

	m := &Manifest{
		Kind:    "agent",
		BaseDir: baseDir,
		Source:  source,
	}

	var instrRaw string
	var instrLine int
	for i := 0; i+1 < len(root.Content); i += 2 {
		k, v := root.Content[i], root.Content[i+1]
		switch k.Value {
		case "kind":
			s, err := decodeStringNode(source, "kind", v)
			if err != nil {
				return nil, err
			}
			if s != "" && s != "agent" {
				return nil, manifestErr(source, v.Line, "unsupported kind %q (expected \"agent\")", s)
			}
			if s != "" {
				m.Kind = s
			}
		case "name":
			s, err := decodeStringNode(source, "name", v)
			if err != nil {
				return nil, err
			}
			m.Name = strings.TrimSpace(s)
		case "version":
			n, err := decodeIntNode(source, "version", v)
			if err != nil {
				return nil, err
			}
			if n < 0 {
				return nil, manifestErr(source, v.Line, "version must be >= 0, got %d", n)
			}
			m.Version = n
		case "instructions":
			s, err := decodeStringNode(source, "instructions", v)
			if err != nil {
				return nil, err
			}
			instrRaw = strings.TrimSpace(s)
			instrLine = v.Line
		case "model":
			mm, err := parseManifestModel(source, v)
			if err != nil {
				return nil, err
			}
			m.Model = mm
		case "tools":
			tools, err := parseManifestTools(source, v)
			if err != nil {
				return nil, err
			}
			m.Tools = tools
		case "nudges":
			nudges, err := parseManifestNudges(source, v)
			if err != nil {
				return nil, err
			}
			m.Nudges = nudges
		case "mcp_servers":
			servers, err := parseManifestMCPServers(source, v)
			if err != nil {
				return nil, err
			}
			m.MCPServers = servers
		case "storage":
			st, err := parseManifestStorage(source, v)
			if err != nil {
				return nil, err
			}
			m.Storage = st
		case "sandbox":
			sb, err := parseManifestSandbox(source, v)
			if err != nil {
				return nil, err
			}
			m.Sandbox = sb
		case "pruner":
			pr, err := parseManifestPruner(source, v)
			if err != nil {
				return nil, err
			}
			m.Pruner = pr
		case "explorer":
			ex, err := parseManifestExplorer(source, v)
			if err != nil {
				return nil, err
			}
			m.Explorer = ex
		case "limits":
			lim, err := parseManifestLimits(source, v)
			if err != nil {
				return nil, err
			}
			m.Limits = lim
		case "retry":
			r, err := parseManifestRetry(source, v)
			if err != nil {
				return nil, err
			}
			m.Retry = r
		default:
			return nil, manifestErr(source, k.Line, "unknown field %q", k.Value)
		}
	}

	if m.Name == "" {
		return nil, manifestErr(source, 1, "missing required field \"name\"")
	}
	if instrRaw == "" {
		return nil, manifestErr(source, 1, "missing required field \"instructions\"")
	}
	resolved, file, err := resolveManifestInstructions(source, instrRaw, instrLine, fsys, baseDir)
	if err != nil {
		return nil, err
	}
	m.Instructions = resolved
	if fsys == nil {
		for _, f := range []string{source, file} {
			if f != "" {
				m.Files = append(m.Files, f)
			}
		}
	}
	return m, nil
}

// ValidateManifest checks all tools, model plug, plug options, and storage
// plugs against the runtime and host options, reporting exact line numbers.
func ValidateManifest(m *Manifest, opts ManifestOptions) error {
	if m == nil {
		return fmt.Errorf("%w: nil manifest", ErrInvalidManifest)
	}
	src := m.Source
	if src == "" {
		src = "axon.yaml"
	}

	// Validate storage plugs.
	if use := m.Storage.Sessions.Use; use != "" && use != "ram" {
		if _, ok := sessionPlug(use); !ok {
			return manifestErr(src, m.Storage.Sessions.UseLine, "unknown sessions plug %q (expected one of: %s)", use, sessionPlugNames())
		}
	}
	if use := m.Storage.Memory.Use; use != "" {
		if _, ok := memoryPlug(use); !ok {
			return manifestErr(src, m.Storage.Memory.UseLine, "unknown memory plug %q (expected one of: %s)", use, memoryPlugNames())
		}
	}

	if use := m.Storage.Traces.Use; use != "" {
		if _, ok := tracePlug(use); !ok {
			return manifestErr(src, m.Storage.Traces.UseLine, "unknown traces plug %q (expected one of: %s)", use, tracePlugNames())
		}
	}

	// Validate every listed tool (including tools marked off, so typos never hide).
	for _, t := range m.Tools {
		knownBuiltin := isBuiltinCapability(t.Name)
		_, knownBundle := opts.ToolBundles[t.Name]
		if !knownBuiltin && !knownBundle {
			return manifestErr(src, t.Line, "unknown tool %q", t.Name)
		}
		if err := validateManifestToolOptions(src, t); err != nil {
			return err
		}
	}

	// Validate model plug and plug-specific options.
	plug, err := resolveManifestModelPlug(src, m.Model, opts)
	if err != nil {
		return err
	}
	if len(m.Model.Options) > 0 {
		if plug == nil {
			// Pick deterministic first option line.
			keys := sortedKeys(m.Model.Options)
			k := keys[0]
			return manifestErr(src, m.Model.OptionLines[k], "unknown model field %q", k)
		}
		controls := plug.Controls()
		for _, k := range sortedKeys(m.Model.Options) {
			ctrl := findControl(controls, k)
			if ctrl == nil {
				return manifestErr(src, m.Model.OptionLines[k], "unknown model field %q for plug %q", k, plug.Name())
			}
			val := m.Model.Options[k]
			if ctrl.Kind == ControlBool {
				if s, ok := val.(string); ok {
					b, okWord := parseBoolWord(s)
					if !okWord {
						return manifestErr(src, m.Model.OptionLines[k], "model field %q expects on/off or true/false, got %q", k, s)
					}
					val = b
					m.Model.Options[k] = b
				}
			}
			if err := ValidateControlValue(controls, k, val); err != nil {
				return manifestErr(src, m.Model.OptionLines[k], "model field %q: %v", k, err)
			}
		}
	}

	return nil
}

// NewFromManifest validates m and constructs a ready-to-run Agent.
func NewFromManifest(m *Manifest, opts ManifestOptions) (*Agent, error) {
	if err := ValidateManifest(m, opts); err != nil {
		return nil, err
	}

	settings := opts.Settings
	applyManifestToSettings(&settings, m)

	model := opts.Model
	if model == nil {
		use := m.Model.Use
		modelName := m.Model.Model
		if use == "" {
			return nil, manifestErr(m.Source, max(1, m.Model.UseLine), "model.use is required when no Model is supplied")
		}
		if modelName == "" {
			return nil, manifestErr(m.Source, max(1, m.Model.ModelLine), "model.model is required when no Model is supplied")
		}
		var err error
		model, err = settings.NewModel(use, modelName, true)
		if err != nil {
			return nil, err
		}
	}

	sess := opts.Session
	if sess == nil {
		sess = NewMemorySession()
		if open, ok := sessionPlug(m.Storage.Sessions.Use); ok {
			store, name, err := open(SessionOpen{Settings: settings.WithDefaults(), Fresh: opts.Fresh, Tell: opts.tell})
			if err != nil {
				return nil, err
			}
			if sess, err = OpenSession(store, name); err != nil {
				return nil, err
			}
		}
	}

	var builtins []string
	var tools []Tool
	for _, t := range m.Tools {
		if !t.Enabled {
			continue
		}
		if isBuiltinCapability(t.Name) {
			builtins = append(builtins, t.Name)
		}
		if bundle, ok := opts.ToolBundles[t.Name]; ok && len(bundle) > 0 {
			when, _ := t.Options["when"].([]Moment)
			for _, tool := range bundle {
				if tool.OnMoment != nil && len(when) > 0 {
					tool.When = when
				}
				tools = append(tools, tool)
			}
		}
	}
	tools = append(tools, opts.ExtraTools...)

	mcpServers := append([]MCPServer(nil), m.MCPServers...)
	mcpServers = append(mcpServers, opts.MCPServers...)

	maxIter := opts.MaxIterations
	if maxIter == 0 {
		maxIter = m.Limits.MaxIterations
	}

	nudges := append([]Nudge(nil), m.Nudges...)
	nudges = append(nudges, opts.ExtraNudges...)

	// Traces that can't be kept cost the traces, not the run.
	traces, err := m.OpenTraces(settings, opts.tell)
	if err != nil {
		opts.tell("nothing is traced: " + err.Error())
	}
	agentVer := ""
	if m.Version > 0 {
		agentVer = strconv.Itoa(m.Version)
	}
	a, err := New(Config{
		Name:          m.Name,
		Version:       opts.Version,
		AgentVersion:  agentVer,
		Traces:        traces,
		Approve:       opts.Approve,
		Runner:        opts.Runner,
		Model:         model,
		SystemPrompt:  m.Instructions,
		Builtins:      builtins,
		Nudges:        nudges,
		Tools:         tools,
		MCPServers:    mcpServers,
		Pruner:        opts.Pruner,
		Explorers:     opts.Explorers,
		TitleModel:    opts.TitleModel,
		Cwd:           opts.Cwd,
		Session:       sess,
		OnEvent:       opts.OnEvent,
		OnActivity:    opts.OnActivity,
		Settings:      settings,
		MaxIterations: maxIter,
		ResultNote:    opts.ResultNote,
	})
	if err != nil && traces != nil {
		_ = traces.Close()
	}
	return a, err
}

// tell shows the user one line.
func (o ManifestOptions) tell(text string) {
	if o.OnEvent != nil {
		o.OnEvent(context.Background(), Event{Kind: KindInfo, Time: time.Now(), Text: text})
	}
}

func applyManifestToSettings(settings *Settings, m *Manifest) {
	if m.Model.MaxTokens > 0 {
		settings.Model.MaxTokens = m.Model.MaxTokens
	}
	if m.Model.ContextLimit != nil {
		lim := *m.Model.ContextLimit
		settings.Model.ContextLimit = &lim
	}
	if m.Model.RequestTimeout > 0 {
		settings.Model.RequestTimeout = m.Model.RequestTimeout
	}
	if m.Model.IdleTimeout > 0 {
		settings.Model.IdleTimeout = m.Model.IdleTimeout
	}
	if m.Model.ReasoningEffort != "" {
		settings.Model.ReasoningEffort = m.Model.ReasoningEffort
	}
	if m.Model.ExcludeReasoning {
		settings.Model.ExcludeReasoning = true
	}
	if m.Model.Temperature != nil {
		v := *m.Model.Temperature
		settings.Model.Temperature = &v
	}
	if len(m.Model.Options) > 0 {
		if settings.Model.Options == nil {
			settings.Model.Options = map[string]any{}
		}
		for k, v := range m.Model.Options {
			settings.Model.Options[k] = v
		}
	}
	if m.Model.Route != "" && m.Model.Use != "" && m.Model.Model != "" {
		*settings = settings.WithRoute(m.Model.Use, m.Model.Model, m.Model.Route)
	}
	if m.Storage.Sessions.DataDir != "" {
		settings.Session.DataDir = m.Storage.Sessions.DataDir
	}
	if m.Storage.Sessions.Path != "" {
		settings.Session.Path = m.Storage.Sessions.Path
	}
	if m.Storage.Memory.Use != "" {
		settings.Memory.Use = m.Storage.Memory.Use
	}
	if m.Pruner != nil {
		if m.Pruner.Mode != "" {
			settings.Pruner.Mode = m.Pruner.Mode
		}
		if m.Pruner.TriggerTokens > 0 {
			settings.Pruner.TriggerTokens = m.Pruner.TriggerTokens
		}
		if m.Pruner.GrowthTokens > 0 {
			settings.Pruner.GrowthTokens = m.Pruner.GrowthTokens
		}
		if m.Pruner.MaxTokens > 0 {
			settings.Pruner.MaxTokens = m.Pruner.MaxTokens
		}
		if m.Pruner.Timeout > 0 {
			settings.Pruner.Timeout = m.Pruner.Timeout
		}
	}
	if m.Explorer != nil {
		if m.Explorer.MaxRounds > 0 {
			settings.Explorer.MaxRounds = m.Explorer.MaxRounds
		}
		if m.Explorer.MaxTokens > 0 {
			settings.Explorer.MaxTokens = m.Explorer.MaxTokens
		}
		if m.Explorer.Timeout > 0 {
			settings.Explorer.Timeout = m.Explorer.Timeout
		}
	}
	if m.Retry != nil {
		if m.Retry.MaxAttempts > 0 {
			settings.Retry.MaxAttempts = m.Retry.MaxAttempts
		}
		if m.Retry.BackoffCap > 0 {
			settings.Retry.BackoffCap = m.Retry.BackoffCap
		}
		if len(m.Retry.OnStatus) > 0 {
			settings.Retry.OnStatus = append([]int(nil), m.Retry.OnStatus...)
		}
	}
	for _, t := range m.Tools {
		if !t.Enabled || len(t.Options) == 0 {
			continue
		}
		applyToolOptions(settings, t)
	}
	settings.Brother.Off = !m.HasTool("brother")
	settings.Review.Off = !m.HasTool("judge")
}

func applyToolOptions(settings *Settings, t ManifestTool) {
	tc := &settings.Tools
	setInt := func(dst *int, key string) {
		if v, ok := t.Options[key].(int); ok {
			*dst = v
		}
	}
	setString := func(dst *string, key string) {
		if v, ok := t.Options[key].(string); ok {
			*dst = v
		}
	}
	when, _ := t.Options["when"].([]Moment)
	switch t.Name {
	case "read", toolRead:
		if v, ok := t.Options["lines"].(int); ok {
			tc.Read.Lines = v
		}
		if v, ok := t.Options["max_bytes"].(Bytes); ok {
			tc.Read.MaxBytes = v
		}
	case "shell", toolExec:
		if v, ok := t.Options["timeout"].(Duration); ok {
			tc.Exec.Timeout = v
		}
		if v, ok := t.Options["max_timeout"].(Duration); ok {
			tc.Exec.MaxTimeout = v
		}
		if v, ok := t.Options["output_bytes"].(Bytes); ok {
			tc.Exec.OutputBytes = v
		}
		if v, ok := t.Options["tail_lines"].(int); ok {
			tc.Exec.TailLines = v
		}
		if v, ok := t.Options["max_tail_lines"].(int); ok {
			tc.Exec.MaxTailLines = v
		}
		if v, ok := t.Options["kill_grace"].(Duration); ok {
			tc.Exec.KillGrace = v
		}
		if v, ok := t.Options["bash_output_max_bytes"].(Bytes); ok {
			tc.BashOutput.MaxBytes = v
		}
	case toolSearch:
		if v, ok := t.Options["timeout"].(Duration); ok {
			tc.Search.Timeout = v
		}
		if v, ok := t.Options["max_matches"].(int); ok {
			tc.Search.MaxMatches = v
		}
		if v, ok := t.Options["output_bytes"].(Bytes); ok {
			tc.Search.OutputBytes = v
		}
	case toolMemory:
		settings.Memory.When = when
		setString(&settings.Memory.Path, "path")
	case toolGoal:
		settings.Goals.When = when
	case "brother":
		b := &settings.Brother
		setInt(&b.MaxCalls, "max_calls")
		setInt(&b.VisualMaxCalls, "visual_max_calls")
		setInt(&b.DriftEvery, "drift_every")
		setInt(&b.DelegateMaxCalls, "delegate_max_calls")
	case "judge":
		r := &settings.Review
		r.When = when
		setInt(&r.MaxCalls, "max_calls")
		setInt(&r.VisualMaxCalls, "visual_max_calls")
		setInt(&r.MaxRounds, "max_rounds")
		setString(&r.Contract, "contract")
		setString(&r.Probe, "probe")
		if v, ok := t.Options["required"].(bool); ok {
			r.Required = v
		}
	}
}

func resolveManifestModelPlug(src string, mm ManifestModel, opts ManifestOptions) (ModelPlug, error) {
	if mm.Use == "" {
		return nil, nil
	}
	// Check registered ModelPlugs by name or endpoint match.
	if plug := opts.Settings.ModelPlug(mm.Use); plug != nil {
		return plug, nil
	}
	for _, p := range opts.Settings.ModelPlugs {
		if p != nil && strings.EqualFold(p.Name(), mm.Use) {
			return p, nil
		}
	}
	for _, p := range RegisteredModelPlugs() {
		if strings.EqualFold(p.Name(), mm.Use) {
			return p, nil
		}
	}
	// Check configured providers in Settings.
	if _, ok := opts.Settings.Providers[mm.Use]; ok {
		return nil, nil
	}
	// When the caller injected a direct Model stub (e.g. unit test) without
	// configuring Settings.Providers and without plug-specific options, accept it.
	if opts.Model != nil && len(opts.Settings.Providers) == 0 && len(mm.Options) == 0 {
		return nil, nil
	}
	return nil, manifestErr(src, mm.UseLine, "unknown model plug %q", mm.Use)
}

func findControl(controls []ModelControl, key string) *ModelControl {
	for i := range controls {
		if controls[i].Key == key {
			return &controls[i]
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// YAML node parsers with exact line numbers
// ---------------------------------------------------------------------------

func manifestRootMap(doc *yaml.Node) *yaml.Node {
	if doc == nil {
		return nil
	}
	if doc.Kind == yaml.DocumentNode && len(doc.Content) > 0 {
		if doc.Content[0].Kind == yaml.MappingNode {
			return doc.Content[0]
		}
		return nil
	}
	if doc.Kind == yaml.MappingNode {
		return doc
	}
	return nil
}

func manifestErr(source string, line int, format string, args ...any) error {
	return fmt.Errorf("%w: %s: line %d: %s", ErrInvalidManifest, source, line, fmt.Sprintf(format, args...))
}

func decodeStringNode(source, field string, n *yaml.Node) (string, error) {
	if n.Kind != yaml.ScalarNode {
		return "", manifestErr(source, n.Line, "%s must be a string", field)
	}
	if n.Tag == "!!null" {
		return "", nil
	}
	return n.Value, nil
}

func decodeIntNode(source, field string, n *yaml.Node) (int, error) {
	if n.Kind != yaml.ScalarNode {
		return 0, manifestErr(source, n.Line, "%s must be an integer", field)
	}
	var v int
	if err := n.Decode(&v); err != nil {
		return 0, manifestErr(source, n.Line, "%s must be an integer, got %q", field, n.Value)
	}
	return v, nil
}

func decodeFloatNode(source, field string, n *yaml.Node) (float64, error) {
	if n.Kind != yaml.ScalarNode {
		return 0, manifestErr(source, n.Line, "%s must be a number", field)
	}
	var v float64
	if err := n.Decode(&v); err != nil {
		return 0, manifestErr(source, n.Line, "%s must be a number, got %q", field, n.Value)
	}
	return v, nil
}

func decodeBoolWordNode(source, field string, n *yaml.Node) (bool, error) {
	if n.Kind != yaml.ScalarNode {
		return false, manifestErr(source, n.Line, "%s must be on/off or true/false", field)
	}
	b, ok := parseBoolWord(n.Value)
	if !ok {
		return false, manifestErr(source, n.Line, "%s must be on/off or true/false, got %q", field, n.Value)
	}
	return b, nil
}

// parseBoolWord parses YAML 1.1/1.2 boolean words so bare "off"/"no" in YAML v3
// are never misread as truthy non-empty strings.
func parseBoolWord(s string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true", "on", "yes":
		return true, true
	case "false", "off", "no":
		return false, true
	default:
		return false, false
	}
}

func decodeDurationNode(source, field string, n *yaml.Node) (Duration, error) {
	var d Duration
	if err := n.Decode(&d); err != nil {
		return 0, manifestErr(source, n.Line, "%s: %v", field, err)
	}
	return d, nil
}

func decodeBytesNode(source, field string, n *yaml.Node) (Bytes, error) {
	var b Bytes
	if err := n.Decode(&b); err != nil {
		return 0, manifestErr(source, n.Line, "%s: %v", field, err)
	}
	return b, nil
}

func decodeStringSliceNode(source, field string, n *yaml.Node) ([]string, error) {
	if n.Kind == yaml.ScalarNode && n.Tag == "!!null" {
		return nil, nil
	}
	if n.Kind != yaml.SequenceNode {
		return nil, manifestErr(source, n.Line, "%s must be a list of strings", field)
	}
	var out []string
	for _, item := range n.Content {
		s, err := decodeStringNode(source, field, item)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

func parseManifestModel(source string, n *yaml.Node) (ManifestModel, error) {
	if n.Kind == yaml.ScalarNode && n.Tag == "!!null" {
		return ManifestModel{}, nil
	}
	if n.Kind != yaml.MappingNode {
		return ManifestModel{}, manifestErr(source, n.Line, "model must be a mapping")
	}
	mm := ManifestModel{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		switch k.Value {
		case "use":
			s, err := decodeStringNode(source, "model.use", v)
			if err != nil {
				return ManifestModel{}, err
			}
			mm.Use = strings.TrimSpace(s)
			mm.UseLine = v.Line
		case "model":
			s, err := decodeStringNode(source, "model.model", v)
			if err != nil {
				return ManifestModel{}, err
			}
			mm.Model = strings.TrimSpace(s)
			mm.ModelLine = v.Line
		case "max_tokens":
			val, err := decodeIntNode(source, "model.max_tokens", v)
			if err != nil {
				return ManifestModel{}, err
			}
			mm.MaxTokens = val
		case "context_limit":
			val, err := decodeIntNode(source, "model.context_limit", v)
			if err != nil {
				return ManifestModel{}, err
			}
			if val < 0 {
				return ManifestModel{}, manifestErr(source, v.Line, "model.context_limit must be >= 0, got %d", val)
			}
			mm.ContextLimit = &val
		case "request_timeout":
			d, err := decodeDurationNode(source, "model.request_timeout", v)
			if err != nil {
				return ManifestModel{}, err
			}
			mm.RequestTimeout = d
		case "idle_timeout":
			d, err := decodeDurationNode(source, "model.idle_timeout", v)
			if err != nil {
				return ManifestModel{}, err
			}
			mm.IdleTimeout = d
		case "reasoning_effort":
			s, err := decodeStringNode(source, "model.reasoning_effort", v)
			if err != nil {
				return ManifestModel{}, err
			}
			mm.ReasoningEffort = strings.TrimSpace(s)
		case "exclude_reasoning":
			b, err := decodeBoolWordNode(source, "model.exclude_reasoning", v)
			if err != nil {
				return ManifestModel{}, err
			}
			mm.ExcludeReasoning = b
		case "temperature":
			f, err := decodeFloatNode(source, "model.temperature", v)
			if err != nil {
				return ManifestModel{}, err
			}
			mm.Temperature = &f
		case "route":
			s, err := decodeStringNode(source, "model.route", v)
			if err != nil {
				return ManifestModel{}, err
			}
			mm.Route = strings.TrimSpace(s)
		case "only":
			b, err := decodeBoolWordNode(source, "model.only", v)
			if err != nil {
				return ManifestModel{}, err
			}
			mm.Only = b
		case "vision":
			b, err := decodeBoolWordNode(source, "model.vision", v)
			if err != nil {
				return ManifestModel{}, err
			}
			mm.Vision = &b
		default:
			if mm.Options == nil {
				mm.Options = map[string]any{}
				mm.OptionLines = map[string]int{}
			}
			var raw any
			if err := v.Decode(&raw); err != nil {
				return ManifestModel{}, manifestErr(source, v.Line, "model.%s: %v", k.Value, err)
			}
			mm.Options[k.Value] = raw
			mm.OptionLines[k.Value] = k.Line
		}
	}
	return mm, nil
}

func parseManifestTools(source string, n *yaml.Node) ([]ManifestTool, error) {
	if n.Kind == yaml.ScalarNode && n.Tag == "!!null" {
		return nil, nil
	}
	if n.Kind != yaml.MappingNode {
		return nil, manifestErr(source, n.Line, "tools must be a mapping")
	}
	var out []ManifestTool
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		mt := ManifestTool{
			Name:    strings.TrimSpace(k.Value),
			Enabled: true,
			Line:    k.Line,
		}
		switch v.Kind {
		case yaml.ScalarNode:
			if v.Tag == "!!null" || strings.TrimSpace(v.Value) == "" {
				mt.Enabled = true
			} else {
				b, ok := parseBoolWord(v.Value)
				if !ok {
					return nil, manifestErr(source, v.Line, "tool %q: expected on, off, or mapping, got %q", mt.Name, v.Value)
				}
				mt.Enabled = b
			}
		case yaml.MappingNode:
			mt.Options = map[string]any{}
			mt.OptionLines = map[string]int{}
			for j := 0; j+1 < len(v.Content); j += 2 {
				okKey, okVal := v.Content[j], v.Content[j+1]
				if okKey.Value == "enabled" {
					b, err := decodeBoolWordNode(source, "tools."+mt.Name+".enabled", okVal)
					if err != nil {
						return nil, err
					}
					mt.Enabled = b
					continue
				}
				if okKey.Value == "when" {
					when, err := decodeMoments(source, "tools."+mt.Name+".when", okVal)
					if err != nil {
						return nil, err
					}
					mt.Options["when"] = when
				} else {
					mt.Options[okKey.Value] = okVal
				}
				mt.OptionLines[okKey.Value] = okKey.Line
			}
		default:
			return nil, manifestErr(source, v.Line, "tool %q: expected on, off, or mapping", mt.Name)
		}
		out = append(out, mt)
	}
	return out, nil
}

// decodeMoments reads one moment or a list of them.
func decodeMoments(source, field string, n *yaml.Node) ([]Moment, error) {
	items := []*yaml.Node{n}
	if n.Kind == yaml.SequenceNode {
		items = n.Content
	}
	var out []Moment
	for _, item := range items {
		s, err := decodeStringNode(source, field, item)
		if err != nil {
			return nil, err
		}
		if s = strings.TrimSpace(s); !IsKnownMoment(s) {
			return nil, manifestErr(source, item.Line, "unknown moment %q", s)
		}
		out = append(out, Moment(s))
	}
	return out, nil
}

func parseManifestNudges(source string, n *yaml.Node) ([]Nudge, error) {
	if n.Kind == yaml.ScalarNode && n.Tag == "!!null" {
		return nil, nil
	}
	if n.Kind != yaml.SequenceNode {
		return nil, manifestErr(source, n.Line, "nudges must be a list of {when, say} entries")
	}
	var out []Nudge
	for _, item := range n.Content {
		if item.Kind != yaml.MappingNode {
			return nil, manifestErr(source, item.Line, "nudge entry must be a mapping with when and say")
		}
		var nd Nudge
		nd.Line = item.Line
		var whenLine, sayLine int
		for i := 0; i+1 < len(item.Content); i += 2 {
			k, v := item.Content[i], item.Content[i+1]
			switch k.Value {
			case "when":
				s, err := decodeStringNode(source, "nudges.when", v)
				if err != nil {
					return nil, err
				}
				nd.When = Moment(strings.TrimSpace(s))
				whenLine = v.Line
			case "say":
				s, err := decodeStringNode(source, "nudges.say", v)
				if err != nil {
					return nil, err
				}
				nd.Say = strings.TrimRight(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
				sayLine = v.Line
			case "max":
				val, err := decodeIntNode(source, "nudges.max", v)
				if err != nil {
					return nil, err
				}
				if val < 0 {
					return nil, manifestErr(source, v.Line, "nudges.max must be >= 0, got %d", val)
				}
				nd.Max = val
			default:
				return nil, manifestErr(source, k.Line, "unknown nudge field %q", k.Value)
			}
		}
		if nd.When == "" {
			return nil, manifestErr(source, item.Line, "nudge missing required field \"when\"")
		}
		if !IsKnownMoment(string(nd.When)) {
			return nil, manifestErr(source, whenLine, "unknown moment %q", nd.When)
		}
		if strings.TrimSpace(nd.Say) == "" {
			if sayLine == 0 {
				sayLine = item.Line
			}
			return nil, manifestErr(source, sayLine, "nudge missing required field \"say\"")
		}
		out = append(out, nd)
	}
	return out, nil
}

func validateManifestToolOptions(source string, t ManifestTool) error {
	if len(t.Options) == 0 {
		return nil
	}
	if when, ok := t.Options["when"].([]Moment); ok {
		line := t.OptionLines["when"]
		switch t.Name {
		case toolMemory, "judge":
		case toolGoal:
			// These two are what goal itself says at its moment.
			if slices.Contains(when, MomentAboutToFinishUnchecked) || slices.Contains(when, MomentAboutToFinishFailingCheck) {
				return manifestErr(source, line, "goal can not wait for a moment it makes itself")
			}
		default:
			if isBuiltinCapability(t.Name) {
				return manifestErr(source, line, "unknown option %q for tool %q", "when", t.Name)
			}
		}
	}
	for _, k := range sortedKeys(t.Options) {
		node, isNode := t.Options[k].(*yaml.Node)
		if !isNode {
			continue
		}
		line := t.OptionLines[k]
		switch t.Name {
		case "read", toolRead:
			switch k {
			case "lines":
				v, err := decodeIntNode(source, "tools."+t.Name+".lines", node)
				if err != nil {
					return err
				}
				t.Options[k] = v
			case "max_bytes":
				v, err := decodeBytesNode(source, "tools."+t.Name+".max_bytes", node)
				if err != nil {
					return err
				}
				t.Options[k] = v
			default:
				return manifestErr(source, line, "unknown option %q for tool %q", k, t.Name)
			}
		case "shell", toolExec:
			switch k {
			case "timeout", "max_timeout", "kill_grace":
				v, err := decodeDurationNode(source, "tools."+t.Name+"."+k, node)
				if err != nil {
					return err
				}
				t.Options[k] = v
			case "output_bytes", "bash_output_max_bytes":
				v, err := decodeBytesNode(source, "tools."+t.Name+"."+k, node)
				if err != nil {
					return err
				}
				t.Options[k] = v
			case "tail_lines", "max_tail_lines":
				v, err := decodeIntNode(source, "tools."+t.Name+"."+k, node)
				if err != nil {
					return err
				}
				t.Options[k] = v
			default:
				return manifestErr(source, line, "unknown option %q for tool %q", k, t.Name)
			}
		case toolSearch:
			switch k {
			case "timeout":
				v, err := decodeDurationNode(source, "tools.grep.timeout", node)
				if err != nil {
					return err
				}
				t.Options[k] = v
			case "max_matches":
				v, err := decodeIntNode(source, "tools.grep.max_matches", node)
				if err != nil {
					return err
				}
				t.Options[k] = v
			case "output_bytes":
				v, err := decodeBytesNode(source, "tools.grep.output_bytes", node)
				if err != nil {
					return err
				}
				t.Options[k] = v
			default:
				return manifestErr(source, line, "unknown option %q for tool %q", k, t.Name)
			}
		case toolMemory, "brother", "judge":
			var v any
			var err error
			field := "tools." + t.Name + "." + k
			switch t.Name + "." + k {
			case "memory.path", "judge.contract", "judge.probe":
				v, err = decodeStringNode(source, field, node)
			case "brother.max_calls", "brother.visual_max_calls", "brother.drift_every", "brother.delegate_max_calls",
				"judge.max_calls", "judge.visual_max_calls", "judge.max_rounds":
				v, err = decodeIntNode(source, field, node)
			case "judge.required":
				v, err = decodeBoolWordNode(source, field, node)
			default:
				return manifestErr(source, line, "unknown option %q for tool %q", k, t.Name)
			}
			if err != nil {
				return err
			}
			t.Options[k] = v
		default:
			if isBuiltinCapability(t.Name) {
				return manifestErr(source, line, "unknown option %q for tool %q", k, t.Name)
			}
			// Host-provided tool bundle: decode generic value for now.
			var raw any
			if err := node.Decode(&raw); err != nil {
				return manifestErr(source, line, "tools.%s.%s: %v", t.Name, k, err)
			}
			t.Options[k] = raw
		}
	}
	return nil
}

func parseManifestSandbox(source string, n *yaml.Node) (*ManifestSandbox, error) {
	if n.Kind == yaml.ScalarNode && n.Tag == "!!null" {
		return nil, nil
	}
	if n.Kind != yaml.MappingNode {
		return nil, manifestErr(source, n.Line, "sandbox must be a mapping")
	}
	sb := &ManifestSandbox{Folders: map[string]string{}}
	parseSwitch := func(v *yaml.Node) (bool, error) {
		switch strings.ToLower(strings.TrimSpace(v.Value)) {
		case "on", "true", "yes":
			return true, nil
		case "off", "false", "no":
			return false, nil
		default:
			return false, manifestErr(source, v.Line, "expected on/off or true/false")
		}
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		switch k.Value {
		case "internet":
			b, err := parseSwitch(v)
			if err != nil {
				return nil, err
			}
			sb.Internet = &b
		case "copy":
			b, err := parseSwitch(v)
			if err != nil {
				return nil, err
			}
			sb.Copy = b
		case "outside":
			b, err := parseSwitch(v)
			if err != nil {
				return nil, err
			}
			sb.Outside = b
		case "screen":
			b, err := parseSwitch(v)
			if err != nil {
				return nil, err
			}
			sb.Screen = b
		case "time":
			d, err := time.ParseDuration(strings.TrimSpace(v.Value))
			if err != nil {
				return nil, manifestErr(source, v.Line, "invalid sandbox.time: %v", err)
			}
			sb.Time = Duration(d)
		case "folders":
			if v.Kind != yaml.MappingNode {
				return nil, manifestErr(source, v.Line, "sandbox.folders must be a mapping")
			}
			for j := 0; j+1 < len(v.Content); j += 2 {
				mode := strings.ToLower(strings.TrimSpace(v.Content[j+1].Value))
				if mode != "read" && mode != "write" && mode != "off" {
					return nil, manifestErr(source, v.Content[j+1].Line, "sandbox.folders mode must be read, write, or off")
				}
				sb.Folders[v.Content[j].Value] = mode
			}
		case "secrets":
			return nil, manifestErr(source, k.Line, "sandbox.secrets does not work yet; the sandbox never sees your keys")
		default:
			return nil, manifestErr(source, k.Line, "unknown sandbox field %q", k.Value)
		}
	}
	return sb, nil
}

func parseManifestStorage(source string, n *yaml.Node) (ManifestStorage, error) {
	if n.Kind == yaml.ScalarNode && n.Tag == "!!null" {
		return ManifestStorage{}, nil
	}
	if n.Kind != yaml.MappingNode {
		return ManifestStorage{}, manifestErr(source, n.Line, "storage must be a mapping")
	}
	var st ManifestStorage
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		switch k.Value {
		case "sessions":
			sess, err := parseManifestSessionStorage(source, v)
			if err != nil {
				return ManifestStorage{}, err
			}
			st.Sessions = sess
		case "memory":
			use, line, err := parseMemoryStorage(source, v)
			if err != nil {
				return ManifestStorage{}, err
			}
			st.Memory = ManifestMemoryStorage{Use: use, UseLine: line}
		case "traces":
			traces, err := parseTraceStorage(source, v)
			if err != nil {
				return ManifestStorage{}, err
			}
			st.Traces = traces
		default:
			return ManifestStorage{}, manifestErr(source, k.Line, "unknown storage field %q", k.Value)
		}
	}
	return st, nil
}

// parseMemoryStorage reads `memory: <plug>` or `memory: {use: <plug>}`.
func parseMemoryStorage(source string, n *yaml.Node) (use string, line int, err error) {
	if n.Kind == yaml.MappingNode {
		if len(n.Content) == 0 {
			return "", n.Line, nil
		}
		if k := n.Content[0]; k.Value != "use" || len(n.Content) > 2 {
			if k.Value == "use" {
				k = n.Content[2]
			}
			return "", 0, manifestErr(source, k.Line, "unknown storage.memory field %q", k.Value)
		}
		n = n.Content[1]
	}
	if n.Tag == "!!null" {
		return "", n.Line, nil
	}
	use, err = decodeStringNode(source, "storage.memory", n)
	return strings.TrimSpace(use), n.Line, err
}

// parseTraceStorage reads storage.traces: <plug>, or {use: <plug>, keep: 30d}.
func parseTraceStorage(source string, n *yaml.Node) (t ManifestTraceStorage, err error) {
	t.UseLine = n.Line
	if n.Tag == "!!null" {
		return t, nil
	}
	if n.Kind != yaml.MappingNode {
		t.Use, err = decodeStringNode(source, "storage.traces", n)
		t.Use = strings.TrimSpace(t.Use)
		return t, err
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		text, err := decodeStringNode(source, "storage.traces."+k.Value, v)
		if err != nil {
			return t, err
		}
		text = strings.TrimSpace(text)
		switch k.Value {
		case "use":
			t.Use, t.UseLine = text, v.Line
		case "keep":
			if text == "forever" {
				continue
			}
			days, err := strconv.Atoi(strings.TrimSuffix(text, "d"))
			if err != nil || days < 1 || !strings.HasSuffix(text, "d") {
				return t, manifestErr(source, v.Line, "storage.traces.keep must be forever or a number of days like 30d, not %q", text)
			}
			t.Keep = time.Duration(days) * 24 * time.Hour
		default:
			return t, manifestErr(source, k.Line, "unknown storage.traces field %q", k.Value)
		}
	}
	return t, nil
}

func parseManifestSessionStorage(source string, n *yaml.Node) (ManifestSessionStorage, error) {
	if n.Kind == yaml.ScalarNode && n.Tag == "!!null" {
		return ManifestSessionStorage{}, nil
	}
	if n.Kind == yaml.ScalarNode {
		return ManifestSessionStorage{Use: strings.TrimSpace(n.Value), UseLine: n.Line}, nil
	}
	if n.Kind != yaml.MappingNode {
		return ManifestSessionStorage{}, manifestErr(source, n.Line, "storage.sessions must be a mapping")
	}
	var s ManifestSessionStorage
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		switch k.Value {
		case "use":
			val, err := decodeStringNode(source, "storage.sessions.use", v)
			if err != nil {
				return ManifestSessionStorage{}, err
			}
			s.Use = strings.TrimSpace(val)
			s.UseLine = v.Line
		case "data_dir":
			val, err := decodeStringNode(source, "storage.sessions.data_dir", v)
			if err != nil {
				return ManifestSessionStorage{}, err
			}
			s.DataDir = strings.TrimSpace(val)
		case "path":
			val, err := decodeStringNode(source, "storage.sessions.path", v)
			if err != nil {
				return ManifestSessionStorage{}, err
			}
			s.Path = strings.TrimSpace(val)
		default:
			return ManifestSessionStorage{}, manifestErr(source, k.Line, "unknown storage.sessions field %q", k.Value)
		}
	}
	return s, nil
}

func parseManifestMCPServers(source string, n *yaml.Node) ([]MCPServer, error) {
	if n.Kind == yaml.ScalarNode && n.Tag == "!!null" {
		return nil, nil
	}
	if n.Kind != yaml.MappingNode {
		return nil, manifestErr(source, n.Line, "mcp_servers must be a mapping")
	}
	byName := map[string]MCPServer{}
	var names []string
	for i := 0; i+1 < len(n.Content); i += 2 {
		nameNode, srvNode := n.Content[i], n.Content[i+1]
		if srvNode.Kind != yaml.MappingNode {
			return nil, manifestErr(source, srvNode.Line, "mcp_servers.%s must be a mapping", nameNode.Value)
		}
		var srv MCPServer
		for j := 0; j+1 < len(srvNode.Content); j += 2 {
			k, v := srvNode.Content[j], srvNode.Content[j+1]
			switch k.Value {
			case "command":
				s, err := decodeStringNode(source, "mcp_servers."+nameNode.Value+".command", v)
				if err != nil {
					return nil, err
				}
				srv.Command = strings.TrimSpace(s)
			case "args":
				list, err := decodeStringSliceNode(source, "mcp_servers."+nameNode.Value+".args", v)
				if err != nil {
					return nil, err
				}
				srv.Args = list
			case "env":
				list, err := decodeStringSliceNode(source, "mcp_servers."+nameNode.Value+".env", v)
				if err != nil {
					return nil, err
				}
				srv.Env = list
			case "isolate_env":
				b, err := decodeBoolWordNode(source, "mcp_servers."+nameNode.Value+".isolate_env", v)
				if err != nil {
					return nil, err
				}
				srv.IsolateEnv = b
			default:
				return nil, manifestErr(source, k.Line, "unknown field %q in mcp_servers.%s", k.Value, nameNode.Value)
			}
		}
		if srv.Command != "" {
			byName[nameNode.Value] = srv
			names = append(names, nameNode.Value)
		}
	}
	sort.Strings(names)
	out := make([]MCPServer, 0, len(names))
	for _, name := range names {
		out = append(out, byName[name])
	}
	return out, nil
}

func parseManifestPruner(source string, n *yaml.Node) (*ManifestPruner, error) {
	if n.Kind == yaml.ScalarNode && n.Tag == "!!null" {
		return nil, nil
	}
	if n.Kind != yaml.MappingNode {
		return nil, manifestErr(source, n.Line, "pruner must be a mapping")
	}
	pr := &ManifestPruner{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		switch k.Value {
		case "provider":
			s, err := decodeStringNode(source, "pruner.provider", v)
			if err != nil {
				return nil, err
			}
			pr.Provider = strings.TrimSpace(s)
		case "model":
			s, err := decodeStringNode(source, "pruner.model", v)
			if err != nil {
				return nil, err
			}
			pr.Model = strings.TrimSpace(s)
		case "mode":
			s, err := decodeStringNode(source, "pruner.mode", v)
			if err != nil {
				return nil, err
			}
			pm := PruneMode(strings.TrimSpace(s))
			if pm != "" && !pm.Valid() {
				return nil, manifestErr(source, v.Line, "pruner.mode %q is invalid", s)
			}
			pr.Mode = pm
		case "trigger_tokens":
			val, err := decodeIntNode(source, "pruner.trigger_tokens", v)
			if err != nil {
				return nil, err
			}
			pr.TriggerTokens = val
		case "growth_tokens":
			val, err := decodeIntNode(source, "pruner.growth_tokens", v)
			if err != nil {
				return nil, err
			}
			pr.GrowthTokens = val
		case "max_tokens":
			val, err := decodeIntNode(source, "pruner.max_tokens", v)
			if err != nil {
				return nil, err
			}
			pr.MaxTokens = val
		case "timeout":
			d, err := decodeDurationNode(source, "pruner.timeout", v)
			if err != nil {
				return nil, err
			}
			pr.Timeout = d
		default:
			return nil, manifestErr(source, k.Line, "unknown pruner field %q", k.Value)
		}
	}
	return pr, nil
}

func parseManifestExplorer(source string, n *yaml.Node) (*ManifestExplorer, error) {
	if n.Kind == yaml.ScalarNode && n.Tag == "!!null" {
		return nil, nil
	}
	if n.Kind != yaml.MappingNode {
		return nil, manifestErr(source, n.Line, "explorer must be a mapping")
	}
	ex := &ManifestExplorer{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		switch k.Value {
		case "provider":
			s, err := decodeStringNode(source, "explorer.provider", v)
			if err != nil {
				return nil, err
			}
			ex.Provider = strings.TrimSpace(s)
		case "model":
			s, err := decodeStringNode(source, "explorer.model", v)
			if err != nil {
				return nil, err
			}
			ex.Model = strings.TrimSpace(s)
		case "models":
			list, err := decodeStringSliceNode(source, "explorer.models", v)
			if err != nil {
				return nil, err
			}
			ex.Models = list
		case "max_rounds":
			val, err := decodeIntNode(source, "explorer.max_rounds", v)
			if err != nil {
				return nil, err
			}
			ex.MaxRounds = val
		case "max_tokens":
			val, err := decodeIntNode(source, "explorer.max_tokens", v)
			if err != nil {
				return nil, err
			}
			ex.MaxTokens = val
		case "timeout":
			d, err := decodeDurationNode(source, "explorer.timeout", v)
			if err != nil {
				return nil, err
			}
			ex.Timeout = d
		default:
			return nil, manifestErr(source, k.Line, "unknown explorer field %q", k.Value)
		}
	}
	return ex, nil
}

func parseManifestLimits(source string, n *yaml.Node) (ManifestLimits, error) {
	if n.Kind == yaml.ScalarNode && n.Tag == "!!null" {
		return ManifestLimits{}, nil
	}
	if n.Kind != yaml.MappingNode {
		return ManifestLimits{}, manifestErr(source, n.Line, "limits must be a mapping")
	}
	var lim ManifestLimits
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		switch k.Value {
		case "max_iterations":
			val, err := decodeIntNode(source, "limits.max_iterations", v)
			if err != nil {
				return ManifestLimits{}, err
			}
			if val < 0 {
				return ManifestLimits{}, manifestErr(source, v.Line, "limits.max_iterations must be >= 0, got %d", val)
			}
			lim.MaxIterations = val
		default:
			return ManifestLimits{}, manifestErr(source, k.Line, "unknown limits field %q", k.Value)
		}
	}
	return lim, nil
}

func parseManifestRetry(source string, n *yaml.Node) (*RetryConfig, error) {
	if n.Kind == yaml.ScalarNode && n.Tag == "!!null" {
		return nil, nil
	}
	if n.Kind != yaml.MappingNode {
		return nil, manifestErr(source, n.Line, "retry must be a mapping")
	}
	r := &RetryConfig{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		switch k.Value {
		case "max_attempts":
			val, err := decodeIntNode(source, "retry.max_attempts", v)
			if err != nil {
				return nil, err
			}
			r.MaxAttempts = val
		case "backoff_cap":
			d, err := decodeDurationNode(source, "retry.backoff_cap", v)
			if err != nil {
				return nil, err
			}
			r.BackoffCap = d
		case "on_status":
			if v.Kind != yaml.SequenceNode {
				return nil, manifestErr(source, v.Line, "retry.on_status must be a list of status codes")
			}
			for _, item := range v.Content {
				code, err := strconv.Atoi(strings.TrimSpace(item.Value))
				if err != nil {
					return nil, manifestErr(source, item.Line, "retry.on_status must be integers, got %q", item.Value)
				}
				r.OnStatus = append(r.OnStatus, code)
			}
		default:
			return nil, manifestErr(source, k.Line, "unknown retry field %q", k.Value)
		}
	}
	return r, nil
}

func resolveManifestInstructions(source, raw string, line int, fsys fs.FS, baseDir string) (text, file string, err error) {
	if !looksLikeInstructionPath(raw) {
		return raw, "", nil
	}
	if fsys != nil {
		p := raw
		if baseDir != "" && baseDir != "." {
			p = path.Join(baseDir, raw)
		}
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			return "", "", manifestErr(source, line, "read instructions %q: %v", raw, err)
		}
		return strings.TrimRight(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n"), "", nil
	}
	p := raw
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			p = filepath.Join(home, p[2:])
		}
	} else if !filepath.IsAbs(p) && baseDir != "" {
		p = filepath.Join(baseDir, p)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return "", "", manifestErr(source, line, "read instructions %q: %v", raw, err)
	}
	return strings.TrimRight(string(data), "\r\n"), p, nil
}

func looksLikeInstructionPath(v string) bool {
	if strings.ContainsAny(v, " \n\t") {
		return false
	}
	if len(v) >= 3 && ((v[0] >= 'a' && v[0] <= 'z') || (v[0] >= 'A' && v[0] <= 'Z')) && v[1] == ':' && (v[2] == '\\' || v[2] == '/') {
		return true
	}
	return strings.HasSuffix(v, ".md") ||
		strings.HasSuffix(v, ".txt") ||
		strings.HasPrefix(v, "./") ||
		strings.HasPrefix(v, "../") ||
		strings.HasPrefix(v, `.\`) ||
		strings.HasPrefix(v, `..\`) ||
		strings.HasPrefix(v, "/") ||
		strings.HasPrefix(v, "~/") ||
		strings.HasPrefix(v, `~\`)
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
