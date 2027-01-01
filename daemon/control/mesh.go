package control

import (
	"context"
	"net/http"
	"strings"
)

// PeerNode is a machine whose daemon can be reached, this one included.
type PeerNode struct {
	Name    string
	BaseURL string // empty for this machine
	HTTP    *http.Client
	Local   bool
}

// Peers returns the machines found, this one always among them.
func (m *Manager) Peers(ctx context.Context) []PeerNode {
	m.mu.RLock()
	fn := m.peersFn
	self := m.machine
	m.mu.RUnlock()
	if fn != nil {
		if list := fn(ctx); len(list) > 0 {
			return list
		}
	}
	return []PeerNode{{Name: self, Local: true}}
}

// ResolvePeerClient returns an HTTPClient targeting machine if it refers to a
// remote peer, or (nil, false) if machine is empty or local.
func (m *Manager) ResolvePeerClient(ctx context.Context, machine string) (*HTTPClient, bool) {
	target := strings.TrimSpace(machine)
	if target == "" || strings.EqualFold(target, m.machine) || strings.EqualFold(target, "local") {
		return nil, false
	}
	for _, p := range m.Peers(ctx) {
		if !p.Local && strings.EqualFold(p.Name, target) && p.BaseURL != "" {
			return &HTTPClient{BaseURL: p.BaseURL, HTTP: p.HTTP}, true
		}
	}
	return nil, false
}
