package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"

	"github.com/atakang7/axon/v2/coding/config"
	"github.com/atakang7/axon/v2/coding/ui"
	axon "github.com/atakang7/axon/v2/runtime"
)

// modelPrefs are the user's model choices.
type modelPrefs struct {
	Favorites []string `json:"favorites,omitempty"`
	Provider  string   `json:"provider,omitempty"` // axon endpoint name, e.g. "openrouter"
	Model     string   `json:"model,omitempty"`
	// Route is the provider tag chosen for Model. It is never inferred: ""
	// means no provider was chosen for this model.
	Route string `json:"route,omitempty"`
	// Routes remembers the choice per model, so switching models and back
	// restores each one's provider instead of asking again.
	Routes map[string]string `json:"routes,omitempty"`
	// Browser controls isolated Chrome DevTools MCP browser tools. Nil defaults
	// to enabled when a Chrome MCP server is available on the host.
	Browser *bool `json:"browser,omitempty"`
	// Mentor controls the persistent Frontier Web Mentor bridge (ChatGPT,
	// Claude, Gemini Web). Nil defaults to enabled when mentor-bridge.cjs exists.
	Mentor     *bool  `json:"mentor,omitempty"`
	MentorSite string `json:"mentor_site,omitempty"` // "chatgpt" (default), "claude", "gemini"
	Maximizer  bool   `json:"maximizer,omitempty"`   // 3-judge parallel Ideal Maximizer mode
	// ReasoningEffort is the universal thinking effort override.
	ReasoningEffort string   `json:"reasoning_effort,omitempty"`
	Temperature     *float64 `json:"temperature,omitempty"`
	// Options holds opaque plug-defined model options (e.g. web_search,
	// verbosity, provider_sort, provider_zdr, middle_out, exclude_reasoning).
	Options map[string]any `json:"options,omitempty"`
	// Mode preserves the user's saved mode ("default" or "agile") across prefs saves.
	Mode string `json:"mode,omitempty"`
	// Theme remembers the user's chosen TUI color palette ("signal", "cobalt", etc.).
	Theme string `json:"theme,omitempty"`
}

// legacyOptionKeys are top-level fields older models.json files stored before
// plug options moved under Options. Reading folds them into Options so
// existing user preferences keep working unchanged.
var legacyOptionKeys = []string{
	"exclude_reasoning",
	"web_search",
	"verbosity",
	"provider_sort",
	"provider_zdr",
	"middle_out",
}

// UnmarshalJSON loads both the current Options map and legacy top-level option
// fields from older models.json files.
func (p *modelPrefs) UnmarshalJSON(data []byte) error {
	type alias modelPrefs
	var decoded alias
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*p = modelPrefs(decoded)
	var raw map[string]any
	if json.Unmarshal(data, &raw) == nil {
		for _, k := range legacyOptionKeys {
			v, ok := raw[k]
			if !ok || v == nil || v == "" || v == false {
				continue
			}
			if p.Options == nil {
				p.Options = map[string]any{}
			}
			if _, exists := p.Options[k]; !exists {
				p.Options[k] = v
			}
		}
	}
	return nil
}

// routeFor is the provider tag remembered for model, or "" when none was
// chosen. The older single-model field counts for the model it belongs to.
func (p modelPrefs) routeFor(model string) string {
	if tag := p.Routes[model]; tag != "" {
		return tag
	}
	if p.Model == model {
		return p.Route
	}
	return ""
}

// setRoute remembers tag as the provider chosen for model. An empty tag
// forgets the choice rather than guessing one.
func (p *modelPrefs) setRoute(model, tag string) {
	p.Model, p.Route = model, tag
	if tag == "" {
		delete(p.Routes, model)
		return
	}
	if p.Routes == nil {
		p.Routes = map[string]string{}
	}
	p.Routes[model] = tag
}

// useRouteFor points the single-model fields at model and its remembered
// provider, so switching models restores that model's route.
func (p *modelPrefs) useRouteFor(model string) {
	p.Model = model
	p.Route = p.routeFor(model)
}

func prefsPath() string {
	if dir := config.UserDir(); dir != "" {
		return filepath.Join(dir, "models.json")
	}
	return ""
}

func loadModelPrefs() modelPrefs {
	var p modelPrefs
	if path := prefsPath(); path != "" {
		if data, err := os.ReadFile(path); err == nil {
			_ = json.Unmarshal(data, &p)
		}
	}
	return p
}

func saveModelPrefs(p modelPrefs) error {
	path := prefsPath()
	if path == "" {
		return fmt.Errorf("no user config directory to save model preferences in")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, _ := json.MarshalIndent(p, "", "  ") // plain fields: cannot fail
	return axon.WriteFileAtomic(path, data)
}

// updatePrefs changes the saved choices, starting from what is on disk: another
// process may have written them since this one last looked.
func updatePrefs(change func(*modelPrefs)) error {
	p := loadModelPrefs()
	change(&p)
	return saveModelPrefs(p)
}

// setMentor switches the mentor. An empty site or nil maximizer keeps the
// saved one.
func (p *modelPrefs) setMentor(on bool, site string, maximizer *bool) {
	p.Mentor = &on
	if site != "" {
		p.MentorSite = site
	}
	if maximizer != nil {
		p.Maximizer = *maximizer
	}
}

func (p *modelPrefs) setFavorite(id string, on bool) {
	out := p.Favorites[:0:0]
	for _, f := range p.Favorites {
		if f != id {
			out = append(out, f)
		}
	}
	if on {
		out = append(out, id)
	}
	p.Favorites = out
}

// overlay lays the saved model choices over m. A choice never made leaves the
// configured value.
func (p modelPrefs) overlay(m *axon.ModelConfig) {
	if p.ReasoningEffort != "" {
		m.ReasoningEffort = p.ReasoningEffort
	}
	if p.Temperature != nil {
		m.Temperature = p.Temperature
	}
	if len(p.Options) > 0 {
		if m.Options == nil {
			m.Options = map[string]any{}
		}
		for k, v := range p.Options {
			if v == nil || v == "" || v == false {
				continue
			}
			m.Options[k] = v
		}
	}
}

// applyOpts makes the changes opts asks for, in the saved choices and in the
// running model settings alike.
func (p *modelPrefs) applyOpts(m *axon.ModelConfig, opts ui.ModelOpts) {
	if opts.ReasoningEffort != nil {
		p.ReasoningEffort = *opts.ReasoningEffort
		m.ReasoningEffort = *opts.ReasoningEffort
	}
	if opts.ClearTemp {
		p.Temperature, m.Temperature = nil, nil
	} else if opts.Temperature != nil {
		saved, live := *opts.Temperature, *opts.Temperature
		p.Temperature, m.Temperature = &saved, &live
	}
	if len(opts.Options) > 0 {
		if p.Options == nil {
			p.Options = map[string]any{}
		}
		if m.Options == nil {
			m.Options = map[string]any{}
		}
		for k, v := range opts.Options {
			if v == nil || v == "" || v == false {
				delete(p.Options, k)
				delete(m.Options, k)
			} else {
				p.Options[k] = v
				m.Options[k] = v
			}
		}
		// Keep legacy ExcludeReasoning flag synchronized when toggled via plug controls.
		if v, ok := opts.Options["exclude_reasoning"]; ok {
			b, _ := v.(bool)
			m.ExcludeReasoning = b
		}
	}
}

// effectiveModelOptions returns a fresh map of active plug options for m.
func effectiveModelOptions(m axon.ModelConfig) map[string]any {
	out := maps.Clone(m.Options)
	if out == nil {
		out = map[string]any{}
	}
	if m.ExcludeReasoning {
		out["exclude_reasoning"] = true
	}
	return out
}
