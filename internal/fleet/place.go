package fleet

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"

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
	var wg sync.WaitGroup
	for i := range all {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
			defer cancel()
			all[i].list, all[i].err = d.Projects(ctx, via(all[i].machine))
		})
	}
	wg.Wait()

	var known, silent []string
	answered := false
	for _, f := range all {
		if f.err != nil {
			silent = append(silent, f.machine)
			continue
		}
		answered = true
		for _, p := range f.list {
			if sameName(p.Name, project) {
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
		return "", "", fmt.Errorf("there is no project %q, so nothing was started.%s If they mean one of these, use its name; if they want something new, call again with new_project=true: %s", project, off, strings.Join(known, ", "))
	}
	if at = machine; at == "" || strings.EqualFold(at, "local") {
		at = self
	}
	made, err := d.NewProject(ctx, via(at), folderName(project))
	if err != nil {
		return "", "", fmt.Errorf("could not make a folder for %s: %w", project, err)
	}
	return at, made.Path, nil
}

// sameName compares names as they are said: "my shop" is my-shop and MyShop.
func sameName(a, b string) bool { return spoken(a) != "" && spoken(a) == spoken(b) }

func spoken(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

func folderName(s string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}), "-")
}
