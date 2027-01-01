package control

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"
)

// PeerNode is a machine whose daemon can be reached, this one included.
type PeerNode struct {
	Name    string
	BaseURL string // empty for this machine
	Token   string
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

// peerWait is how long a machine that doesn't answer may hold up the others.
const peerWait = 1500 * time.Millisecond

// EveryCard is the cards of every machine that answers, newest first.
func (m *Manager) EveryCard(ctx context.Context) []WorkCard {
	all, _ := m.ListCards(ctx, false)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, p := range m.Peers(ctx) {
		if p.Local || p.BaseURL == "" {
			continue
		}
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, peerWait)
			defer cancel()
			cards, err := (&HTTPClient{BaseURL: p.BaseURL, Token: p.Token}).ListCards(ctx, false)
			if err != nil {
				return // it is off or out of reach
			}
			mu.Lock()
			all = append(all, cards...)
			mu.Unlock()
		})
	}
	wg.Wait()
	sort.Slice(all, func(i, j int) bool { return all[i].CreatedAt.After(all[j].CreatedAt) })
	return all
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
			return &HTTPClient{BaseURL: p.BaseURL, Token: p.Token}, true
		}
	}
	return nil, false
}
