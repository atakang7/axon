package axon

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// ControlKind describes how a window renders a model plug's button or setting.
type ControlKind string

const (
	ControlBool   ControlKind = "bool"
	ControlChoice ControlKind = "choice"
	ControlNumber ControlKind = "number"
	ControlString ControlKind = "string"
)

// ControlOption is one selectable value for a ControlChoice control.
type ControlOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// ModelControl describes one button or switch offered by a model plug.
// The runtime never reads or interprets these controls; it hands them from
// the plug to windows so every window draws whatever the plug advertises.
type ModelControl struct {
	Key         string          `json:"key"`
	Kind        ControlKind     `json:"kind"`
	Label       string          `json:"label"`
	Help        string          `json:"help,omitempty"`
	Command     string          `json:"command,omitempty"`
	Badge       string          `json:"badge,omitempty"`
	BadgeStyle  string          `json:"badge_style,omitempty"`
	Quick       bool            `json:"quick,omitempty"`
	Choices     []ControlOption `json:"choices,omitempty"`
	Min         *float64        `json:"min,omitempty"`
	Max         *float64        `json:"max,omitempty"`
	Step        *float64        `json:"step,omitempty"`
	Placeholder string          `json:"placeholder,omitempty"`
}

// ModelInfo is optionally implemented by a Model (including wrappers) to
// report its concrete model identifier and image-input capability.
type ModelInfo interface {
	Model() string
	AcceptsImages() bool
}

// ModelBuild carries the resolved provider and model settings handed to a
// ModelPlug when building a Model. Plug-specific settings travel opaquely in
// Model.Options and Routing.
type ModelBuild struct {
	EndpointName string
	Endpoint     Endpoint
	Provider     Provider
	Model        ModelConfig
	PolicyActive bool
	Routing      map[string]any
	PreferFree   bool
}

// ModelPlug adapts a specific model product to the runtime.
// The runtime speaks plain Chat Completions and knows no provider product by
// name; a plug claims matching endpoints and brings its own request options,
// routing, vision lookup, free variants, and UI controls.
type ModelPlug interface {
	// Name uniquely identifies the plug.
	Name() string

	// Matches reports whether this plug handles requests for endpoint.
	Matches(endpointName string, ep Endpoint) bool

	// AllowsUnlistedModels reports whether any model ID may be selected on
	// this endpoint even when not enumerated in Endpoint.Models.
	AllowsUnlistedModels() bool

	// Controls describes the buttons/options this plug exposes to windows.
	Controls() []ModelControl

	// ValidateOption validates a single option key/value pair for this plug.
	ValidateOption(key string, value any) error

	// NewModel constructs a Model for the resolved provider and settings.
	NewModel(build ModelBuild) (Model, error)
}

// EmbedderPlug is an optional interface a ModelPlug may implement to provide
// text embeddings for memory search.
type EmbedderPlug interface {
	NewEmbedder(ep Endpoint) TextEmbedder
}

var (
	modelPlugsMu sync.RWMutex
	modelPlugs   []ModelPlug
)

// RegisterModelPlug registers a ModelPlug globally, replacing any previous
// plug with the same Name. Plugs typically register themselves from init().
func RegisterModelPlug(p ModelPlug) {
	if p == nil || p.Name() == "" {
		return
	}
	modelPlugsMu.Lock()
	defer modelPlugsMu.Unlock()
	for i, existing := range modelPlugs {
		if existing.Name() == p.Name() {
			modelPlugs[i] = p
			return
		}
	}
	modelPlugs = append(modelPlugs, p)
}

// RegisteredModelPlugs returns a snapshot of the globally registered plugs.
func RegisteredModelPlugs() []ModelPlug {
	modelPlugsMu.RLock()
	defer modelPlugsMu.RUnlock()
	return slices.Clone(modelPlugs)
}

// ModelPlug returns the plug matching endpoint, checking r.ModelPlugs first
// and then globally registered plugs. Returns nil when no plug claims it.
func (r Settings) ModelPlug(endpoint string) ModelPlug {
	ep, ok := r.Providers[endpoint]
	if !ok {
		return nil
	}
	for _, p := range r.ModelPlugs {
		if p != nil && p.Matches(endpoint, ep) {
			return p
		}
	}
	for _, p := range RegisteredModelPlugs() {
		if p.Matches(endpoint, ep) {
			return p
		}
	}
	return nil
}

// ModelControls returns the UI controls advertised by the plug matching
// endpoint, or nil when no plug matches.
func (r Settings) ModelControls(endpoint string) []ModelControl {
	p := r.ModelPlug(endpoint)
	if p == nil {
		return nil
	}
	return p.Controls()
}

// ValidateControlValue checks a single control value against its declaration.
// Plugs can use this in ValidateOption so validation rules stay consistent.
func ValidateControlValue(controls []ModelControl, key string, value any) error {
	var ctrl *ModelControl
	for i := range controls {
		if controls[i].Key == key {
			ctrl = &controls[i]
			break
		}
	}
	if ctrl == nil {
		return fmt.Errorf("unknown model option %q", key)
	}
	if value == nil {
		return nil
	}
	switch ctrl.Kind {
	case ControlBool:
		if _, ok := value.(bool); !ok {
			return fmt.Errorf("option %q expects a boolean", key)
		}
	case ControlChoice:
		s, ok := value.(string)
		if !ok {
			return fmt.Errorf("option %q expects a string", key)
		}
		if s == "" {
			return nil
		}
		for _, ch := range ctrl.Choices {
			if ch.Value == s {
				return nil
			}
		}
		return fmt.Errorf("invalid %s %q", ctrl.Label, s)
	case ControlNumber:
		var v float64
		switch n := value.(type) {
		case float64:
			v = n
		case int:
			v = float64(n)
		case int64:
			v = float64(n)
		default:
			return fmt.Errorf("option %q expects a number", key)
		}
		if ctrl.Min != nil && v < *ctrl.Min {
			return fmt.Errorf("%s must be at least %g", ctrl.Label, *ctrl.Min)
		}
		if ctrl.Max != nil && v > *ctrl.Max {
			return fmt.Errorf("%s must be at most %g", ctrl.Label, *ctrl.Max)
		}
	case ControlString:
		if _, ok := value.(string); !ok {
			return fmt.Errorf("option %q expects a string", key)
		}
	}
	return nil
}

// AppName labels outgoing model requests with the running application name.
// Order: AXON_APP env, the Kubernetes namespace, the executable name.
func AppName() string {
	if v := strings.TrimSpace(os.Getenv("AXON_APP")); v != "" {
		return v
	}
	if b, err := os.ReadFile("/var/run/secrets/kubernetes.io/serviceaccount/namespace"); err == nil && len(b) > 0 {
		return strings.TrimSpace(string(b))
	}
	if exe, err := os.Executable(); err == nil {
		// axon.exe, axon.exe.new.26220 (mid-update) and axon.old are all "axon".
		name, _, _ := strings.Cut(filepath.Base(exe), ".")
		return name
	}
	return "axon"
}

// EstimateRequestTokens estimates the prompt token count of req for model
// using the runtime's calibrated token meter.
func EstimateRequestTokens(model string, req Request) (int, error) {
	payload, err := requestPayloadBytes(req)
	if err != nil {
		return 0, err
	}
	return meter.tokens(model, payload), nil
}

// UnusableReply names why msg cannot be treated as an answer, or "" when it can.
func UnusableReply(msg *Msg) string {
	return unusableReply(msg)
}

// selfCard tells the model what it actually is and can do, so it does not
// overreach (seeing images it cannot see) or underuse what it has.
func selfCard(model string, acceptsImages bool) string {
	see := "You cannot see images: never claim to; judge renders by the screenshot tool's reported problems and eval results."
	if acceptsImages {
		see = "You can see images: check your own screenshots and fix what is plainly broken (blank canvas, loader stuck, overlap, cut-off text, the fixes you were given not landing)."
	}
	return "# YOU\nModel: " + model + ". " + see + " You own the task end to end: plan it, build it, check it, and finish it."
}
