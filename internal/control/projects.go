package control

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/atakang7/axon/v2/internal/letters"
)

// Project is a folder an agent can work in, on the machine that was asked.
type Project struct {
	Name    string    `json:"name"`
	Path    string    `json:"path"`
	Branch  string    `json:"branch,omitempty"`
	Stack   []string  `json:"stack,omitempty"`
	Updated time.Time `json:"updated"`
}

// PlainName reports whether name can be a project's folder as it is.
func PlainName(name string) bool {
	return name != "" && len(name) <= 80 && name == strings.TrimSpace(name) &&
		!strings.ContainsAny(name, "/\\:*?\"<>|\x00\r\n\t") && !strings.HasPrefix(name, ".") &&
		!strings.HasPrefix(name, "_") && !strings.HasSuffix(name, ".")
}

// ProjectIn is the project a window's title speaks of ("style.css - shop",
// "~/code/shop: zsh"): the longest name it holds as a word of its own. Two that
// fit equally well are none, as a guess would send work to the wrong folder.
func ProjectIn(title string, list []Project) (Project, bool) {
	var best Project
	tie := false
	for _, p := range list {
		if utf8.RuneCountInString(p.Name) < 2 || len(p.Name) < len(best.Name) || !holdsName(title, p.Name) {
			continue
		}
		tie = len(p.Name) == len(best.Name) && p.Path != best.Path
		best = p
	}
	return best, best.Name != "" && !tie
}

func holdsName(title, name string) bool {
	title, name = letters.Lower(title), letters.Lower(name)
	in := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' }
	for from := 0; ; {
		i := strings.Index(title[from:], name)
		if i < 0 {
			return false
		}
		i += from
		end := i + len(name)
		before, _ := utf8.DecodeLastRuneInString(title[:i])
		after, n := utf8.DecodeRuneInString(title[end:])
		next, _ := utf8.DecodeRuneInString(title[end+n:])
		// "shop.com" and "shop.css" are not the project "shop".
		if !in(before) && before != '.' && !in(after) && (after != '.' || !in(next)) {
			return true
		}
		from = end
	}
}

// Peers lists the machines the daemon knows, itself included.
func (c *HTTPClient) Peers(ctx context.Context) ([]PeerNode, error) {
	var out []PeerNode
	err := c.do(ctx, http.MethodGet, "/v1/peers", nil, &out)
	return out, err
}

// on is a path of this daemon, or of another machine reached through it.
func on(machine, path string) string {
	if machine == "" {
		return "/v1/" + path
	}
	return "/v1/peer/" + url.PathEscape(machine) + "/" + path
}

// On is the same machine-wide API at another machine, reached through this
// daemon.
func (c *HTTPClient) On(machine string) *HTTPClient {
	at := *c
	at.machine = machine
	return &at
}

// Projects lists what can be worked on at a machine; "" is the daemon's own.
func (c *HTTPClient) Projects(ctx context.Context, machine string) ([]Project, error) {
	var out []Project
	err := c.do(ctx, http.MethodGet, on(machine, "projects"), nil, &out)
	return out, err
}

// NewProject makes a project's folder at a machine.
func (c *HTTPClient) NewProject(ctx context.Context, machine, name string) (Project, error) {
	var out Project
	err := c.do(ctx, http.MethodPost, on(machine, "projects"), map[string]string{"name": name}, &out)
	return out, err
}
