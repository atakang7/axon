package control

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

// Whoever starts an agent gets its report. That one rule makes teams: no agent
// is special, and an agent that started others is only an agent with helpers.
// The limits are kept here in code, because a model can ignore instructions.

const (
	// MaxLevels is how deep helpers may start helpers.
	MaxLevels = 3
	// MaxAtOnce is how many helpers of one job may work at the same time, on
	// all machines together.
	MaxAtOnce = 8
)

// ErrLimit means a team is as big as it may get.
var ErrLimit = errors.New("limit reached")

func busy(s AgentStatus) bool {
	return s == StatusStarting || s == StatusWorking || s == StatusInterrupting
}

// House lists the agents of every machine, those of machines that are off
// now as StatusOffline.
func (m *Manager) House(ctx context.Context) ([]AgentState, error) {
	return m.MeshOverview(ctx, true).Agents, nil
}

// mayStart refuses an agent that would make a team too big, or whose starter
// is gone. The caller holds teamMu.
func (m *Manager) mayStart(ctx context.Context, startedBy []string) error {
	if len(startedBy) == 0 {
		return nil // the user
	}
	if len(startedBy) > MaxLevels {
		return fmt.Errorf("%w: helpers may be only %d levels deep; do this part yourself", ErrLimit, MaxLevels)
	}
	starter := startedBy[len(startedBy)-1]
	if m.isMine(starter) {
		if _, err := m.resolve(starter); err != nil {
			return fmt.Errorf("the agent that asked for this one is gone: %w", err)
		}
	}
	working := 0
	all, _ := m.House(ctx)
	for _, a := range all {
		if len(a.StartedBy) > 0 && a.StartedBy[0] == startedBy[0] && busy(a.Status) {
			working++
		}
	}
	if working >= MaxAtOnce {
		return fmt.Errorf("%w: %d helpers of this job are working already; start the next one when a report comes in", ErrLimit, working)
	}
	return nil
}

func machineOf(agentID string) string {
	if i := strings.LastIndex(agentID, ":w"); i > 0 {
		return agentID[:i]
	}
	return ""
}

func (m *Manager) isMine(agentID string) bool {
	on := machineOf(agentID)
	return on == "" || strings.EqualFold(on, m.machine)
}

// planeOf is the machine an agent runs on.
func (m *Manager) planeOf(ctx context.Context, agentID string) (ControlPlane, error) {
	return m.At(ctx, machineOf(agentID))
}

// At is the machine by that name; empty is this one.
func (m *Manager) At(ctx context.Context, machine string) (ControlPlane, error) {
	if machine == "" || strings.EqualFold(machine, m.machine) {
		return m, nil
	}
	if cli, ok := m.ResolvePeerClient(ctx, machine); ok {
		return cli, nil
	}
	return nil, fmt.Errorf("%s does not answer", machine)
}

// House is Manager.House through a machine's daemon.
func (c *HTTPClient) House(ctx context.Context) ([]AgentState, error) {
	o, err := c.Overview(ctx)
	return o.Agents, err
}

// Overview is every machine, agent and open result card.
func (c *HTTPClient) Overview(ctx context.Context) (o MeshOverview, err error) {
	err = c.do(ctx, "GET", "/v1/mesh/overview?open=1", nil, &o)
	return o, err
}

// At is Manager.At through a machine's daemon.
func (c *HTTPClient) At(ctx context.Context, machine string) (ControlPlane, error) {
	if machine == "" {
		return c, nil
	}
	o, err := c.Overview(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range o.Peers {
		if !strings.EqualFold(p.Name, machine) {
			continue
		}
		if p.Local {
			return c, nil
		}
		if p.Online {
			return &HTTPClient{BaseURL: p.BaseURL, Token: c.Token, HTTP: c.HTTP}, nil
		}
	}
	return nil, fmt.Errorf("%s does not answer", machine)
}

// reportEvery is how often a report is tried again when the machine it goes
// to does not answer, and reportFor for how long.
var (
	reportEvery = 30 * time.Second
	reportFor   = time.Hour
)

// report gives the outcome of a turn to whoever started the agent. An agent
// whose helpers are still working is not done: their reports start its next
// turn, and that one is reported.
func (m *Manager) report(w *managedWorker, st AgentState, outcome string, proof *WorkCard) {
	if len(st.StartedBy) == 0 || m.hasMoreToDo(w, st.ID) {
		return
	}
	text := outcome
	if p := proofLines(proof); p != "" {
		text += "\n\n" + p
	}
	if !m.passUp(w.ctx, st, text, 0) {
		go func() {
			for end := time.Now().Add(reportFor); time.Now().Before(end); {
				select {
				case <-w.ctx.Done():
					return
				case <-time.After(reportEvery):
				}
				if m.passUp(w.ctx, st, text, 0) {
					return
				}
			}
			m.passUp(w.ctx, st, text, 1)
		}()
	}
}

func (m *Manager) hasMoreToDo(w *managedWorker, id string) bool {
	ctx, cancel := context.WithTimeout(w.ctx, 5*time.Second)
	defer cancel()
	all, _ := m.House(ctx)
	for _, a := range all {
		if slices.Contains(a.StartedBy, id) && busy(a.Status) {
			return true
		}
	}
	// After the helpers: one that is done has already put its report here.
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.queue) > 0
}

// passUp sends the report to the nearest starter that still exists, after
// skipping some. It says false when that one's machine does not answer. With
// nobody left it goes to the user, as a card.
func (m *Manager) passUp(ctx context.Context, st AgentState, text string, skip int) bool {
	for i := len(st.StartedBy) - 1 - skip; i >= 0; i-- {
		to := st.StartedBy[i]
		head := fmt.Sprintf("[Report from %s (%s), which you started]", st.Name, st.ID)
		if i < len(st.StartedBy)-1 {
			head = fmt.Sprintf("[Report from %s (%s). The agent that started it is gone, so it comes to you]", st.Name, st.ID)
		}
		cp, err := m.planeOf(ctx, to)
		if err == nil {
			_, err = cp.Send(ctx, to, SendRequest{Prompt: head + "\n" + text, Mode: ModeQueue, Report: true})
		}
		if err == nil {
			return true
		}
		if !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrAlreadyEnded) {
			return false
		}
	}
	_, _ = m.PublishCard(ctx, WorkCard{AgentID: st.ID, Runner: st.Runner, Project: st.Project, Cwd: st.Cwd, Machine: m.machine,
		Kind: CardReview, Headline: st.Name + " reports to you: the agent that started it is gone", Summary: text, orphan: true})
	return true
}

func proofLines(c *WorkCard) string {
	if c == nil {
		return ""
	}
	var out []string
	add := func(label, v string) {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, label+": "+v)
		}
	}
	add("Changed", c.DiffStat)
	add("Checks", c.VerifyStatus)
	add("Preview", c.LiveURL)
	for _, a := range c.Artifacts {
		add("File", a.Path)
	}
	return strings.Join(out, "\n")
}

// ReportLost tells the starters of agents that were cut off when this machine
// restarted. Without it they would wait for ever.
func (m *Manager) ReportLost(ctx context.Context) {
	m.mu.Lock()
	lost := m.lost
	m.lost = nil
	m.mu.Unlock()
	for _, st := range lost {
		text := "It did not finish: its machine restarted while it was working. Send it a message to go on."
		for !m.passUp(ctx, st, text, 0) {
			select {
			case <-ctx.Done():
				return
			case <-time.After(reportEvery):
			}
		}
	}
}

// stopHelpers stops everyone an agent started, on every machine.
func (m *Manager) stopHelpers(ctx context.Context, id string) {
	m.mu.RLock()
	var mine []string
	for k, w := range m.workers {
		w.mu.Lock()
		if slices.Contains(w.state.StartedBy, id) {
			mine = append(mine, k)
		}
		w.mu.Unlock()
	}
	remote := m.peersFn != nil
	m.mu.RUnlock()
	for _, k := range mine {
		_ = m.stopOne(k)
	}
	if !remote {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for _, p := range m.Peers(ctx) {
		if p.Local || p.BaseURL == "" {
			continue
		}
		wg.Go(func() {
			cli := &HTTPClient{BaseURL: p.BaseURL, Token: p.Token}
			all, err := cli.List(ctx)
			if err != nil {
				return
			}
			for _, a := range all {
				// The nearest ones stop their own helpers.
				if n := len(a.StartedBy); n > 0 && slices.Contains(a.StartedBy, id) {
					_ = cli.Stop(ctx, a.ID)
				}
			}
		})
	}
	wg.Wait()
}

// rememberHouse keeps the last list of each machine, so its agents show as
// offline when it goes off instead of vanishing.
func (m *Manager) rememberHouse(o *MeshOverview, answered map[string][]AgentState) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.lastSeen == nil {
		m.lastSeen = map[string][]AgentState{}
	}
	for name, agents := range answered {
		m.lastSeen[name] = agents
	}
	known := map[string]bool{}
	for _, p := range o.Peers {
		known[p.Name] = true
	}
	for name, agents := range m.lastSeen {
		if _, ok := answered[name]; ok || strings.EqualFold(name, m.machine) {
			continue
		}
		if !known[name] {
			o.Peers = append(o.Peers, PeerNode{Name: name})
		}
		for _, a := range agents {
			a.Status, a.CurrentStep, a.CurrentTool = StatusOffline, "", ""
			o.Agents = append(o.Agents, a)
		}
	}
}
