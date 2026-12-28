package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/atakang7/axon/v2/internal/control"
)

// Local is the machine the Fleet is used from. It knows the others.
type Local interface {
	control.ControlPlane
	House(ctx context.Context) ([]control.AgentState, error)
	At(ctx context.Context, machine string) (control.ControlPlane, error)
}

// Fleet holds the agents of the whole house and passes orders on. It does not
// think. The user, voice and every agent use the same functions.
type Fleet struct{ Local Local }

// Find is an agent by its name or id, on any machine.
func (f Fleet) Find(ctx context.Context, name string) (control.AgentState, error) {
	name = strings.TrimSpace(name)
	all, err := f.Local.House(ctx)
	if err != nil {
		return control.AgentState{}, err
	}
	var found, names []control.AgentState
	for _, a := range all {
		if a.ID == name {
			return a, nil
		}
		if strings.EqualFold(a.Name, name) {
			found = append(found, a)
		}
		names = append(names, a)
	}
	list := func(as []control.AgentState) string {
		var out []string
		for _, a := range as {
			out = append(out, fmt.Sprintf("%s (%s)", a.Name, a.ID))
		}
		return strings.Join(out, ", ")
	}
	switch {
	case len(found) == 1:
		return found[0], nil
	case len(found) > 1:
		return control.AgentState{}, fmt.Errorf("more than one agent is called %q, use the id: %s", name, list(found))
	case len(names) == 0:
		return control.AgentState{}, fmt.Errorf("no agent %q; none are running", name)
	}
	return control.AgentState{}, fmt.Errorf("no agent %q; there are %s", name, list(names))
}

func (f Fleet) reach(ctx context.Context, name string) (control.AgentState, control.ControlPlane, error) {
	a, err := f.Find(ctx, name)
	if err != nil {
		return a, nil, err
	}
	if a.Status == control.StatusOffline {
		return a, nil, fmt.Errorf("%s is on %s, which is off; it goes on when that is back", a.Name, a.Machine)
	}
	cp, err := f.Local.At(ctx, a.Machine)
	return a, cp, err
}

// Start starts an agent on spec.Machine, this one when empty.
func (f Fleet) Start(ctx context.Context, spec control.SpawnSpec) (control.AgentState, error) {
	cp, err := f.Local.At(ctx, spec.Machine)
	if err != nil {
		return control.AgentState{}, err
	}
	return cp.Spawn(ctx, spec)
}

// Send gives an agent a message. A busy one drops its work for it when now is
// set, and otherwise reads it next.
func (f Fleet) Send(ctx context.Context, name, message string, now bool) (control.AgentState, error) {
	a, cp, err := f.reach(ctx, name)
	if err != nil {
		return a, err
	}
	mode := control.ModeQueue
	if now {
		mode = control.ModeSteer
	}
	_, err = cp.Send(ctx, a.ID, control.SendRequest{Prompt: message, Mode: mode})
	return a, err
}

// Stop stops an agent and everyone it started.
func (f Fleet) Stop(ctx context.Context, name string) (control.AgentState, error) {
	a, cp, err := f.reach(ctx, name)
	if err != nil {
		return a, err
	}
	return a, cp.Stop(ctx, a.ID)
}

// AgentTool is the Fleet in the hands of the agent that self describes.
// Whatever it starts reports to it.
func AgentTool(local Local, self control.SpawnSpec) (ToolDef, func(ctx context.Context, args json.RawMessage) (string, error)) {
	f := Fleet{local}
	str := func(what string) map[string]any { return map[string]any{"type": "string", "description": what} }
	def := ToolDef{
		Name: "fleet",
		Description: "fleet(action, …) → other agents, on any of the user's machines. start gives one a job of its own: use it when a part can be done separately, or the user asks. " +
			"Its report comes to you as a message when it is done, so do not wait or poll: go on, or end your turn. Check what it says before you pass it on.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action":  map[string]any{"type": "string", "enum": []string{"list", "start", "send", "stop"}},
				"name":    str("a short name you choose for start; the agent to send to or stop"),
				"job":     str("start: everything it must know, it has not read this conversation. send: the message"),
				"worker":  map[string]any{"type": "string", "enum": []string{"axon", "claude", "codex", "antigravity"}, "description": "start: which agent, default axon"},
				"machine": str("start: where, default this machine"),
				"project": str("start: the project's folder name, default yours"),
			},
			"required": []string{"action"},
		},
	}
	return def, func(ctx context.Context, raw json.RawMessage) (string, error) {
		var in struct{ Action, Name, Job, Worker, Machine, Project string }
		if err := json.Unmarshal(raw, &in); err != nil {
			return "", err
		}
		switch in.Action {
		case "list":
			all, err := f.Local.House(ctx)
			if err != nil {
				return "", err
			}
			return Table(all, self.ID), nil
		case "start":
			if strings.TrimSpace(in.Name) == "" || strings.TrimSpace(in.Job) == "" {
				return "", errors.New("start needs a name and a job")
			}
			by := append(append([]string(nil), self.StartedBy...), self.ID)
			spec := control.SpawnSpec{Name: in.Name, Runner: in.Worker, Machine: in.Machine, Project: in.Project,
				InitialPrompt: in.Job, StartedBy: by, Fresh: true}
			if in.Project == "" {
				spec.Project = self.Project
				if in.Machine == "" || strings.EqualFold(in.Machine, self.Machine) {
					spec.Cwd = self.Cwd
				}
			}
			a, err := f.Start(ctx, spec)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("started %s (%s) on %s; its report comes to you", a.Name, a.ID, a.Machine), nil
		case "send":
			a, err := f.Send(ctx, in.Name, in.Job, false)
			if err != nil {
				return "", err
			}
			return "sent to " + a.Name, nil
		case "stop":
			a, err := f.Find(ctx, in.Name)
			if err == nil && a.ID == self.ID {
				err = errors.New("that is you; end your turn instead")
			}
			if err == nil {
				a, err = f.Stop(ctx, a.ID)
			}
			if err != nil {
				return "", err
			}
			return "stopped " + a.Name + " and everyone it started", nil
		}
		return "", fmt.Errorf("unknown action %q", in.Action)
	}
}

// Table is one line per agent, helpers under the one that started them.
func Table(all []control.AgentState, you string) string {
	if len(all) == 0 {
		return "no agents"
	}
	var b strings.Builder
	ids := map[string]bool{}
	for _, a := range all {
		ids[a.ID] = true
	}
	var under func(parent string, depth int)
	under = func(parent string, depth int) {
		for _, a := range all {
			above := ""
			for _, id := range a.StartedBy { // the nearest one that is still there
				if ids[id] {
					above = id
				}
			}
			if above != parent {
				continue
			}
			state := string(a.Status)
			if a.CurrentTool != "" {
				state += ": " + a.CurrentTool
			}
			line := strings.Repeat("  ", depth) + a.Name
			if a.ID == you {
				line += " (you)"
			}
			fmt.Fprintf(&b, "%-28s %-10s %-12s %-8s %s\n", line, a.ID, a.Runner, state, a.Project)
			under(a.ID, depth+1)
		}
	}
	under("", 0)
	return strings.TrimRight(b.String(), "\n")
}
