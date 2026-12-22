package control

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"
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
