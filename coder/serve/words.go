package serve

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/internal/atomicfile"
	axon "github.com/atakang7/axon/v2/runtime"
)

// How Axon's own things are said in ACP.

var toolKinds = map[string]string{
	"bash": "execute", "bg": "execute", "read": "read", "edit": "edit", "write": "edit",
	"grep": "search", "glob": "search", "web_search": "search", "web_fetch": "fetch",
}

func called(id, name, args string) acp.Update {
	u := acp.Update{Kind: acp.UpdateTool, ToolCallID: id, Title: name, ToolKind: "other", Status: "pending"}
	if kind := toolKinds[name]; kind != "" {
		u.ToolKind = kind
	}
	if args == "" {
		return u
	}
	u.RawInput = json.RawMessage(args)
	if !json.Valid(u.RawInput) {
		u.RawInput, _ = json.Marshal(args)
	}
	var at struct {
		Path string `json:"path"`
	}
	if json.Unmarshal(u.RawInput, &at) == nil && filepath.IsAbs(at.Path) {
		u.Locations = []acp.Location{{Path: at.Path}}
	}
	return u
}

func returned(id, text string, failed bool) acp.Update {
	u := acp.Update{Kind: acp.UpdateToolNews, ToolCallID: id, Status: "completed"}
	if failed {
		u.Status = "failed"
	}
	u.RawOutput, _ = json.Marshal(text)
	u.Content, _ = json.Marshal([]map[string]any{{"type": "content", "content": acp.Text(text)}})
	return u
}

func planOf(todos []axon.Todo) acp.Update {
	u := acp.Update{Kind: acp.UpdatePlan, Entries: []acp.PlanEntry{}}
	for _, t := range todos {
		u.Entries = append(u.Entries, acp.PlanEntry{Content: t.Content, Priority: "medium", Status: t.Status})
	}
	return u
}

// resultLimit bounds one tool result told again; the session file keeps all
// of it.
const resultLimit = 16 << 10

// replayOf tells a conversation again, without the system prompt.
func replayOf(msgs []axon.Msg) (out []acp.Update) {
	for _, m := range msgs {
		switch m.Role {
		case "user":
			out = append(out, acp.Said(acp.UpdateUser, m.Content))
		case "assistant":
			if m.Reasoning != "" {
				out = append(out, acp.Said(acp.UpdateThought, m.Reasoning))
			}
			if m.Content != "" {
				out = append(out, acp.Said(acp.UpdateAgent, m.Content))
			}
			for _, c := range m.ToolCalls {
				out = append(out, called(c.ID, c.Function.Name, c.Function.Arguments))
			}
		case "tool":
			out = append(out, returned(m.ToolCallID, shortened(m.Content), m.ToolFailed))
		}
	}
	return out
}

func shortened(s string) string {
	if len(s) <= resultLimit {
		return s
	}
	cut := resultLimit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "\n[...]"
}

// input is a prompt as the agent takes it: its words, then the files that came
// along by their paths, for the model to read with its tools; and the pictures.
func (one *session) input(blocks []acp.Block) (string, []string, error) {
	var words, files, images []string
	for _, b := range blocks {
		switch b.Type {
		case "text":
			words = append(words, b.Text)
		case "image":
			path, err := one.picture(b)
			if err != nil {
				return "", nil, err
			}
			images = append(images, path)
		case "resource_link":
			path := acp.FilePath(b.URI)
			if path == "" {
				words = append(words, b.URI)
				continue
			}
			if _, err := os.Stat(path); err != nil {
				return "", nil, fmt.Errorf("Attached file %s cannot be read", path)
			}
			files = append(files, path)
		case "resource":
			if b.Resource != nil {
				words = append(words, b.Resource.URI+":\n"+b.Resource.Text)
			}
		}
	}
	text := strings.TrimSpace(strings.Join(words, "\n"))
	if len(files) > 0 {
		text = strings.TrimSpace(text + "\n\nAttached files:\n- " + strings.Join(files, "\n- "))
	}
	if text == "" && len(images) > 0 {
		text = "Inspect the attached image."
	}
	if text == "" {
		return "", nil, errors.New("prompt contains no text")
	}
	return text, images, nil
}

// picture is the file an image block shows. One that came as data is kept with
// the sessions, whose log names it.
func (one *session) picture(b acp.Block) (string, error) {
	if b.Data == "" {
		path := acp.FilePath(b.URI)
		if fi, err := os.Stat(path); err != nil || fi.IsDir() {
			return "", fmt.Errorf("Attached image %s cannot be read", path)
		}
		return path, nil
	}
	data, err := base64.StdEncoding.DecodeString(b.Data)
	if err != nil {
		return "", fmt.Errorf("Attached image cannot be read: %w", err)
	}
	_, ext, _ := strings.Cut(b.MimeType, "/")
	switch ext {
	case "png", "jpeg", "gif", "webp":
	default:
		return "", fmt.Errorf("Attached image is of an unknown kind %q", b.MimeType)
	}
	sum := sha256.Sum256(data)
	path := filepath.Join(axon.DataDir(one.launch.Settings), "pictures", hex.EncodeToString(sum[:8])+"."+ext)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	return path, atomicfile.Write(path, data, 0o600)
}

// changes are the commands other windows should hear of.
var changes = map[string]bool{
	"select_model": true, "select_route": true, "select_pruner": true, "select_explorer": true,
	"set_prune_mode": true, "set_context_limit": true, "set_reasoning_effort": true, "set_model_opts": true,
	"reset": true, "change_cwd": true, "undo": true,
}

var efforts = []acp.Choice{
	{Value: "default", Name: "Default"}, {Value: "none", Name: "None"}, {Value: "minimal", Name: "Minimal"},
	{Value: "low", Name: "Low"}, {Value: "medium", Name: "Medium"}, {Value: "high", Name: "High"},
	{Value: "xhigh", Name: "Extra high"}, {Value: "max", Name: "Max"},
}

// options are what any window may choose: the model and how hard it thinks.
func (b *controls) options() []acp.Option {
	now := b.cfg.Provider + "/" + b.cfg.ModelName
	model := acp.Option{ID: "model", Name: "Model", Category: "model", Type: "select", Current: now}
	add := func(provider, name string) {
		v := provider + "/" + name
		if !slices.ContainsFunc(model.Choices, func(c acp.Choice) bool { return c.Value == v }) {
			model.Choices = append(model.Choices, acp.Choice{Value: v, Name: name})
		}
	}
	add(b.cfg.Provider, b.cfg.ModelName)
	for _, id := range b.prefs.Favorites {
		add(b.cfg.Provider, id)
	}
	for _, p := range slices.Sorted(maps.Keys(b.settings.Providers)) {
		for _, m := range slices.Sorted(maps.Keys(b.settings.Providers[p].Models)) {
			add(p, m)
		}
	}
	effort := b.settings.Model.ReasoningEffort
	if effort == "" {
		effort = "default"
	}
	return []acp.Option{model, {ID: "thinking", Name: "Thinking", Category: "thought_level", Type: "select", Current: effort, Choices: efforts}}
}

// optionOrder is the command that sets an option.
func optionOrder(id, value string) (order, error) {
	switch id {
	case "model":
		provider, model, ok := strings.Cut(value, "/")
		if !ok {
			return order{}, acp.Invalid(fmt.Errorf("no model %q", value))
		}
		return order{Type: "select_model", Provider: provider, Model: model}, nil
	case "thinking":
		if value == "default" {
			value = ""
		}
		return order{Type: "set_reasoning_effort", ReasoningEffort: value}, nil
	}
	return order{}, acp.Invalid(fmt.Errorf("no option %q", id))
}
