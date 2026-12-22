package control

import "strings"

// Meant are the agents the user can mean by a name, an ID, a project or
// nothing at all. Work with a set time is meant by its project only with timed,
// and when nobody else is.
func Meant(all []AgentState, said string, timed bool) []AgentState {
	var exact, loose, working, waiting []AgentState
	for _, a := range all {
		aside := a.Kind == KindLater && !a.FiresAt.IsZero()
		switch {
		case a.ID == said:
			return []AgentState{a}
		case aside && (said == "" || About(said, a.Project, a.Cwd)):
			waiting = append(waiting, a)
		case said == "":
			loose = append(loose, a)
			if a.Status == StatusWorking || a.QueueDepth > 0 {
				working = append(working, a)
			}
		case SameName(a.Name, said):
			exact = append(exact, a)
		case About(said, a.Project, a.Cwd):
			loose = append(loose, a)
		}
	}
	hits := exact
	if len(hits) == 0 {
		hits = working
	}
	if len(hits) == 0 {
		hits = loose
	}
	if len(hits) == 0 && timed {
		return waiting
	}
	if said == "" {
		return hits
	}
	return theOne(hits)
}

func onWhich(a AgentState) string {
	m, _, _ := strings.Cut(a.ID, ":")
	return m
}

// theOne leaves whoever the user can only mean out of several on the same
// thing: the one at work, or when all are finished, the last one.
func theOne(hits []AgentState) []AgentState {
	if len(hits) < 2 {
		return hits
	}
	var busy []AgentState
	last := hits[0]
	for _, a := range hits {
		if a.Status == StatusWorking || a.Status == StatusStarting || a.QueueDepth > 0 {
			busy = append(busy, a)
		}
		if a.Cwd != last.Cwd || a.Project != last.Project || onWhich(a) != onWhich(last) {
			return hits // the same name in two places is a question
		}
		if a.UpdatedAt.After(last.UpdatedAt) {
			last = a
		}
	}
	if len(busy) > 0 {
		return busy
	}
	return []AgentState{last}
}
