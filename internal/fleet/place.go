package fleet

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
)

// place finds the machine and folder of a project the user named, so they never
// have to say where it is. Without a match it makes the folder if the project
// is new, and otherwise names what there is: a misheard name must not send an
// agent into a folder it has no business in.
//
// An empty answer leaves the choice to the daemon, as it was before projects
// could be listed.
func (c *Coordinator) place(ctx context.Context, machine, project string, isNew bool) (at, dir string, err error) {
	project, machine = strings.TrimSpace(project), strings.TrimSpace(machine)
	d, ok := c.Local.(*control.HTTPClient)
	if !ok || project == "" || strings.ContainsAny(project, `/\`) {
		return "", "", nil
	}
	peers, err := d.Peers(ctx)
	if err != nil {
		return "", "", nil
	}
	type found struct {
		machine string
		list    []control.Project
		err     error
	}
	var self string
	all := make([]found, 0, len(peers))
	for _, p := range peers {
		if p.Local {
			self = p.Name
		}
		if machine == "" || strings.EqualFold(machine, p.Name) || (p.Local && strings.EqualFold(machine, "local")) {
			all = append(all, found{machine: p.Name})
		}
	}
	via := func(name string) string {
		if name == self {
			return ""
		}
		return name
	}
	has := func(f found) bool {
		return slices.ContainsFunc(f.list, func(p control.Project) bool { return control.SameName(p.Name, project) })
	}
	type answer struct {
		i int
		found
	}
	answers := make(chan answer, len(all))
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	mine := false // whether this machine still has to answer
	for i := range all {
		f, wait := all[i], 4*time.Second
		if f.machine == self { // it is there, however slow
			mine, wait = true, time.Minute
		}
		all[i].err = context.DeadlineExceeded // until it answers
		go func() {
			ctx, cancel := context.WithTimeout(ctx, wait)
			defer cancel()
			f.list, f.err = d.Projects(ctx, via(f.machine))
			answers <- answer{i, f}
		}()
	}
	// A machine that is off is not waited for once the project is found. While
	// it is not, a silent machine may only be busy.
	soon, there := time.After(1500*time.Millisecond), false
	for left := len(all); left > 0 && (mine || soon != nil || !there); {
		select {
		case <-soon:
			soon = nil
		case a := <-answers:
			left--
			all[a.i] = a.found
			there = there || has(a.found)
			if a.machine == self {
				mine = false
				if has(a.found) {
					left = 0 // this machine's copy goes first
				}
			}
		}
	}

	var known, silent []string
	answered := false
	for _, f := range all {
		if f.err != nil {
			silent = append(silent, f.machine)
			continue
		}
		answered = true
		for _, p := range f.list {
			if control.SameName(p.Name, project) {
				if at == "" || f.machine == self { // this machine's copy first
					at, dir = f.machine, p.Path
				}
			}
			known = append(known, p.Name+" on "+f.machine)
		}
	}
	switch {
	case dir != "":
		return at, dir, nil
	case !answered:
		return "", "", nil
	case !isNew:
		if len(known) > 40 {
			known = append(known[:40], "and more")
		}
		off := ""
		if len(silent) > 0 {
			off = " It may be on a machine that does not answer now: " + strings.Join(silent, ", ") + "."
		}
		return "", "", &notThere{fmt.Errorf("there is no project %q, so nothing was started.%s If they mean one of these, use its name; if they want something new, call again with new_project=true: %s", project, off, strings.Join(known, ", "))}
	}
	if at = machine; at == "" || strings.EqualFold(at, "local") {
		at = self
	}
	made, err := d.NewProject(ctx, via(at), control.FolderName(project))
	if err != nil {
		return "", "", fmt.Errorf("could not make a folder for %s: %w", project, err)
	}
	return at, made.Path, nil
}

// spawn starts work where its project is. If that machine is off, the work
// waits for it: the answer is then of KindLater.
func (c *Coordinator) spawn(ctx context.Context, spec control.SpawnSpec, isNew bool) (control.AgentState, string, error) {
	spec.Key = control.NewKey() // the answer can get lost after it started
	st, at, err := c.spawnNow(ctx, spec, isNew)
	if err == nil && spec.Seconds > 0 && (st.Kind != control.KindLater || st.Every != spec.Every) {
		if cp, _, err := c.machine(ctx, at); err == nil {
			_ = cp.Stop(ctx, st.ID)
		}
		return control.AgentState{}, at, errors.New("the Axon on " + at + " is an older one, it can't start work at a set time")
	}
	if err == nil || c.Local == nil || strings.EqualFold(spec.Machine, "local") {
		return st, at, err
	}
	var gone *notThere
	if !errors.As(err, &gone) && !control.Unanswered(err) {
		return st, at, err
	}
	spec.Kind, spec.NewProject = control.KindLater, isNew
	if spec.Machine == "" {
		spec.Machine = at
	}
	kept, lerr := c.Local.Spawn(ctx, spec)
	if lerr != nil {
		return st, at, err
	}
	if kept.Kind != control.KindLater || kept.Every != spec.Every { // an older Axon in the background started it here
		_ = c.Local.Stop(ctx, kept.ID)
		return st, at, err
	}
	return kept, "", nil
}

// notThere is a machine or a project that no machine in reach has.
type notThere struct{ error }

func (c *Coordinator) spawnNow(ctx context.Context, spec control.SpawnSpec, isNew bool) (control.AgentState, string, error) {
	cp, name, err := c.machine(ctx, spec.Machine)
	if err != nil {
		return control.AgentState{}, "", err
	}
	if spec.Cwd == "" {
		at, dir, err := c.place(ctx, spec.Machine, spec.Project, isNew)
		if err != nil {
			return control.AgentState{}, "", err
		}
		if spec.Cwd = dir; at != "" {
			if cp, name, err = c.machine(ctx, at); err != nil {
				return control.AgentState{}, at, err
			}
		}
	}
	spec.Machine = name
	if spec.Seconds > 0 {
		spec.Kind = control.KindLater
	}
	st, err := cp.Spawn(ctx, spec)
	return st, name, err
}
