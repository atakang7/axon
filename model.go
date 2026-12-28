package axon

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/atakang7/axon/v2/internal/model"
)

// Talking to a model service is a part of its own (internal/model). These are
// its words, for everyone who builds with axon.
type (
	Model        = model.Model
	Request      = model.Request
	Stream       = model.Stream
	Provider     = model.Provider
	Msg          = model.Msg
	ToolCall     = model.ToolCall
	ToolSpec     = model.ToolSpec
	Client       = model.Client
	ClientConfig = model.ClientConfig
	APIError     = model.APIError
)

// ErrStreamStalled: the provider went silent in the middle of an answer.
var ErrStreamStalled = model.ErrStreamStalled

// DefaultReferer is the public project URL sent as HTTP-Referer when
// AXON_REFERER is not set.
const DefaultReferer = model.DefaultReferer

// NewClient builds a Model for any OpenAI-compatible endpoint.
func NewClient(cfg ClientConfig) (*Client, error) { return model.NewClient(cfg) }

// AppName labels every call to a model, so OpenRouter's dashboard shows which
// app made it.
func AppName() string { return model.AppName() }

// freeFirst tries a model's free sibling first.
func freeFirst(paid *Client) Model { return model.FreeFirst(paid) }

// selfCard tells the model what it actually is and can do, so it does not
// overreach (seeing images it cannot see) or underuse what it has.
func selfCard(c *Client) string {
	see := "You cannot see images: never claim to; judge renders by the screenshot tool's reported problems and eval results."
	if c.AcceptsImages() {
		see = "You can see images: check your own screenshots and fix what is plainly broken (blank canvas, loader stuck, overlap, cut-off text, the fixes you were given not landing)."
	}
	return "# YOU\nModel: " + c.Model() + ". " + see + " You own the task end to end: plan it, build it, check it, and finish it."
}

// namedImages returns the image files a prompt names by path, so they ride on
// the prompt's own message: a task's target stays in view for the whole task
// instead of being viewed once and cleared with the tool results.
func namedImages(text string, have []string) []string {
	seen := map[string]bool{}
	for _, p := range have {
		seen[filepath.Clean(p)] = true
	}
	var out []string
	for _, f := range strings.FieldsFunc(text, func(r rune) bool {
		return r == ' ' || r == '\n' || r == '\t' || r == '"' || r == '\'' || r == '`' || r == '(' || r == ')' || r == ',' || r == '='
	}) {
		f = strings.TrimRight(f, ".:;")
		switch strings.ToLower(filepath.Ext(f)) {
		case ".png", ".jpg", ".jpeg", ".webp", ".gif":
		default:
			continue
		}
		p := filepath.Clean(f)
		if seen[p] {
			continue
		}
		if st, err := os.Stat(p); err != nil || st.IsDir() || st.Size() > model.MaxImageBytes {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}
