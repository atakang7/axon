package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/timers"
)

// overview is all that is under way and every result, on every machine that answers.
func (c *Coordinator) overview(ctx context.Context, openOnly bool) (control.MeshOverview, error) {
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
		return nil, "", &notThere{fmt.Errorf("%s cannot be reached right now, so nothing was done; reachable: %s", name, strings.Join(up, ", "))}
	}
	return cp, got, nil
}

// move has a timer, or work with a set time, happen at another time.
func (c *Coordinator) move(ctx context.Context, machine, said string, seconds int) (string, string) {
	fail := func(err error) (string, string) { return errJSON(err), "move FAILED: " + err.Error() }
	all, err := c.overview(ctx, false)
	if err != nil {
		return fail(err)
	}
	said, machine = strings.TrimSpace(said), strings.TrimSpace(machine)
	var hits []control.AgentState
	var names []string
	for _, a := range all.Agents {
		if a.FiresAt.IsZero() || machine != "" && !strings.EqualFold(machine, "local") && !strings.EqualFold(machineOf(a), machine) ||
			slices.ContainsFunc(hits, func(h control.AgentState) bool { return h.ID == a.ID }) { // a timer all machines know
			continue
		}
		names = append(names, callIt(a))
		if a.ID == said {
			hits = []control.AgentState{a}
			break
		}
		if said == "" || timers.Means(said, a.ID, a.Name) || control.About(said, a.Project, a.Cwd) {
			hits = append(hits, a)
		}
	}
	if len(hits) != 1 {
		if len(hits) > 1 {
			names = names[:0]
			for _, h := range hits {
				names = append(names, callIt(h))
			}
			return fail(fmt.Errorf("more than one fits, so nothing was done; ask which one: %s", strings.Join(names, ", ")))
		}
		return fail(fmt.Errorf("nothing like that waits for its time; what does: %s", strings.Join(names, ", ")))
	}
	cp, _, err := c.machine(ctx, machineOf(hits[0]))
	if err != nil {
		return fail(err)
	}
	st, err := cp.Configure(ctx, hits[0].ID, control.ConfigPatch{Seconds: &seconds})
	if err != nil {
		return fail(err)
	}
	b, _ := json.Marshal(st)
	return string(b), fmt.Sprintf("moved: %s %s", st.Name, st.CurrentStep)
}

// agent finds who the user means by a name, a project or nothing at all, on
// any machine. It never guesses between two: its error is then a question.
// Work with a set time is not meant by its project, or tonight's work would
// swallow what is wanted now; it is when this is no talk and nobody else is.
// Words that wait for somebody are not them: only more talk joins those.
func (c *Coordinator) agent(ctx context.Context, machine, said string, talk bool) (control.ControlPlane, string, error) {
	said, machine = strings.TrimSpace(said), strings.TrimSpace(machine)
	all, err := c.overview(ctx, false)
	if err != nil {
		return nil, "", err
	}
	var there []control.AgentState
	var names []string
	for _, a := range all.Agents {
		if a.Kind == control.KindTimer || a.Tell && !talk && a.ID != said {
			continue
		}
		if machine != "" && !strings.EqualFold(machine, "local") && !strings.EqualFold(machineOf(a), machine) {
			continue
		}
		there, names = append(there, a), append(names, callIt(a))
	}
	hits := control.Meant(there, said, !talk)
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
	}
	why := "no agent is there"
	if len(names) > 0 {
		why = fmt.Sprintf("no agent is called %q; there are: %s", said, strings.Join(names, ", "))
	}
	for _, p := range all.Peers {
		if machine == "" && !p.Online && !p.Local {
			why += "; " + p.Name + " is off, so who works there can't be seen: if it is there, say it again with that machine and it waits"
		}
	}
	return nil, "", &nobody{errors.New(why)}
}

// lastOf is the last result of a worker or project the user names. Results of
// two places are not one thing: then there is none.
func (c *Coordinator) lastOf(ctx context.Context, machine, said string) (last control.WorkCard, ok bool) {
	said = strings.TrimSpace(said)
	if c.Feedback == nil || said == "" {
		return last, false
	}
	all, err := c.overview(ctx, false)
	if err != nil {
		return last, false
	}
	for _, d := range all.Cards {
		if d.AgentID == "" || d.AgentID != said && !control.About(said, d.Project, d.Cwd) {
			continue
		}
		if machine != "" && !strings.EqualFold(machine, "local") && !strings.EqualFold(machine, d.Machine) {
			continue
		}
		if ok && (d.Machine != last.Machine || d.Cwd != last.Cwd) {
			return control.WorkCard{}, false
		}
		if !ok || d.CreatedAt.After(last.CreatedAt) {
			last, ok = d, true
		}
	}
	return last, ok
}

// called is the name of the machine the user said: "office pc" is office-pc.
func (c *Coordinator) called(ctx context.Context, said string) string {
	said = strings.TrimSpace(said)
	d, ok := c.Local.(*control.HTTPClient)
	if !ok || said == "" || strings.EqualFold(said, "local") {
		return said
	}
	peers, err := d.Peers(ctx)
	if err != nil {
		return said
	}
	name := said
	for _, p := range peers {
		if strings.EqualFold(p.Name, said) {
			return p.Name
		}
		if control.SameName(p.Name, said) {
			name = p.Name
		}
	}
	return name
}

// nobody is an agent that is not there, or no longer.
type nobody struct{ error }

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

// stopTimers stops the timers the user means, and only if they named one:
// "stop" alone is about the work.
func (c *Coordinator) stopTimers(ctx context.Context, said string) string {
	var names []string
	all, _ := c.overview(ctx, true)
	for _, a := range all.Agents {
		if a.Kind != control.KindTimer || !strings.EqualFold(strings.TrimSpace(said), "timers") && !timers.Means(said, a.ID, a.Name) {
			continue
		}
		if cp, _, err := c.machine(ctx, machineOf(a)); err == nil && cp.Stop(ctx, a.ID) == nil {
			names = append(names, a.Name)
		}
	}
	return strings.Join(names, ", ")
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
