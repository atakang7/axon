package fleet

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
)

// overview is every agent and result on every machine that answers. An agent
// that checks another's work is part of that one: nobody asked for it by name.
func (c *Coordinator) overview(ctx context.Context, openOnly bool) (control.MeshOverview, error) {
	all, err := c.everyone(ctx, openOnly)
	checking := map[string]bool{}
	shown := make([]control.AgentState, 0, len(all.Agents))
	for _, a := range all.Agents {
		if a.For == "" {
			shown = append(shown, a)
		} else if a.Status == control.StatusWorking {
			checking[a.For] = true
		}
	}
	for i, a := range shown {
		if checking[a.ID] && a.Status == control.StatusIdle {
			shown[i].Status, shown[i].CurrentStep = control.StatusWorking, "being checked"
		}
	}
	all.Agents = shown
	return all, err
}

func (c *Coordinator) everyone(ctx context.Context, openOnly bool) (control.MeshOverview, error) {
	switch l := c.Local.(type) {
	case *control.HTTPClient:
		return l.Overview(ctx, openOnly)
	case *control.Manager:
		return l.MeshOverview(ctx, openOnly), nil
	}
	agents, err := c.Local.List(ctx)
	if err != nil {
		return control.MeshOverview{}, err
	}
	cards, err := c.Local.ListCards(ctx, openOnly)
	return control.MeshOverview{Agents: agents, Cards: cards}, err
}

// machine is the control plane of a named machine. A name nobody answers to is
// an error: work must not land on another computer than the user said.
func (c *Coordinator) machine(ctx context.Context, name string) (control.ControlPlane, string, error) {
	name = strings.TrimSpace(name)
	cp, got := c.planeFor(name)
	if cp == nil {
		return nil, "", errors.New("Axon is not running in the background on this computer")
	}
	if c.Resolve != nil && name != "" && !strings.EqualFold(name, "local") && !strings.EqualFold(name, got) {
		var up []string
		if all, err := c.overview(ctx, true); err == nil {
			for _, p := range all.Peers {
				if p.Online {
					up = append(up, p.Name)
				}
			}
		}
		return nil, "", fmt.Errorf("%s cannot be reached right now, so nothing was done; reachable: %s", name, strings.Join(up, ", "))
	}
	return cp, got, nil
}

// agent finds who the user means by a name, a project or nothing at all, on
// any machine. It never guesses between two: its error is then a question.
func (c *Coordinator) agent(ctx context.Context, machine, said string) (control.ControlPlane, string, error) {
	said, machine = strings.TrimSpace(said), strings.TrimSpace(machine)
	all, err := c.overview(ctx, false)
	if err != nil {
		return nil, "", err
	}
	var exact, loose, working []control.AgentState
	var names []string
	for _, a := range all.Agents {
		if machine != "" && !strings.EqualFold(machine, "local") && !strings.EqualFold(machineOf(a), machine) {
			continue
		}
		names = append(names, callIt(a))
		switch {
		case said == "":
			loose = append(loose, a)
			if a.Status == control.StatusWorking || a.QueueDepth > 0 {
				working = append(working, a)
			}
		case a.ID == said:
			exact = []control.AgentState{a}
		case strings.EqualFold(a.Name, said):
			exact = append(exact, a)
		case strings.EqualFold(a.Project, said), a.Cwd != "" && strings.EqualFold(filepath.Base(a.Cwd), said):
			loose = append(loose, a)
		}
		if a.ID == said {
			break
		}
	}
	hits := exact
	if len(hits) == 0 {
		hits = working
	}
	if len(hits) == 0 {
		hits = loose
	}
	switch {
	case len(hits) == 1:
		cp, _, err := c.machine(ctx, machineOf(hits[0]))
		return cp, hits[0].ID, err
	case len(hits) > 1:
		which := make([]string, len(hits))
		for i, a := range hits {
			which[i] = callIt(a)
		}
		return nil, "", fmt.Errorf("more than one fits, so nothing was done; ask which one: %s", strings.Join(which, ", "))
	case len(names) == 0:
		return nil, "", errors.New("no agent is there")
	}
	return nil, "", fmt.Errorf("no agent is called %q; there are: %s", said, strings.Join(names, ", "))
}

func machineOf(a control.AgentState) string {
	if m, _, ok := strings.Cut(a.ID, ":"); ok {
		return m
	}
	return a.Machine
}

// callIt is a name the user knows, with the ID to act on.
func callIt(a control.AgentState) string {
	name := a.Name
	if name == "" {
		name = a.Project
	}
	return fmt.Sprintf("%s (%s, %s)", name, a.ID, a.Status)
}

// brief leaves out what only costs reading time: an answer can be 16,000
// characters long, and "how is it going" needs its beginning.
func brief(a control.AgentState) control.AgentState {
	a.LastReply, a.LastUserInput = clip(a.LastReply, 400), clip(a.LastUserInput, 200)
	a.SessionID, a.PID, a.ContextLimit = "", 0, 0
	return a
}

// timersUnderWay are the running timers as entries of the one list.
func (c *Coordinator) timersUnderWay(ctx context.Context) []any {
	if c.Timers == nil {
		return nil
	}
	all, err := c.Timers.List(ctx)
	if err != nil {
		return []any{map[string]any{"kind": "timer", "error": err.Error()}}
	}
	out := make([]any, len(all))
	for i, t := range all {
		out[i] = map[string]any{"kind": "timer", "id": t.ID, "name": t.Label, "fires_at": t.FiresAt,
			"seconds_left": int(time.Until(t.FiresAt).Seconds())}
	}
	return out
}

// stopTimer cancels the timers the user means, and only if they named one:
// "stop" alone is about the work.
func (c *Coordinator) stopTimer(ctx context.Context, said string) int {
	if said = strings.TrimSpace(said); said == "" || c.Timers == nil {
		return 0
	}
	if strings.EqualFold(said, "timers") {
		said = "all"
	}
	n, _ := c.Timers.Cancel(ctx, said)
	return n
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
