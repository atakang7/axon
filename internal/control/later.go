package control

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/atakang7/axon/v2/internal/atomicfile"
	"github.com/atakang7/axon/v2/internal/letters"
	"github.com/atakang7/axon/v2/internal/timers"
)

// KindLater marks work for a machine that is away. It is in the list of what is
// under way, can be added to and stopped like an agent, and starts by itself
// when its machine is back.
const KindLater = "later"

// What SpawnSpec.End can ask for.
const (
	EndStop = "stop"
	EndTurn = "interrupt"
)

// placesEvery is how old what is known about a machine's projects may get.
const placesEvery = 10 * time.Minute

// later is the work that waits, and what is needed to know where it belongs:
// the projects of machines that cannot be asked now.
type later struct {
	file string
	turn sync.Mutex // one hand-over at a time

	mu     sync.Mutex
	Places map[string][]string `json:"places,omitempty"` // by machine
	Work   []laterWork         `json:"work,omitempty"`
	asked  map[string]time.Time
	tries  map[string]try // by work that could not start
	wake   chan struct{}  // something may be due
}

// try is how often work could not start, and until when it is let be.
type try struct {
	n     int
	until time.Time
}

// errFinal is why work cannot start later either.
var errFinal = errors.New("")

// failed counts a start that did not work. The next looks try again at once:
// most of it is over by then. After that ever more rarely, up to once an hour.
func (l *later) failed(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.tries == nil {
		l.tries = map[string]try{}
	}
	t := l.tries[id]
	if t.n++; t.n > 2 {
		t.until = time.Now().Add(min(lookEvery<<min(t.n-3, 10), time.Hour))
	}
	l.tries[id] = t
}

func (l *later) letBe(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return time.Now().Before(l.tries[id].until)
}

type laterWork struct {
	ID   string    `json:"id"`
	Spec SpawnSpec `json:"spec"`
	At   time.Time `json:"at"`
	Due  time.Time `json:"due,omitzero"`   // not before this
	Told bool      `json:"told,omitempty"` // the user knows that it can't start yet
	Cant bool      `json:"cant,omitempty"` // for another reason than its folder
}

// KeepLater lets work wait for machines that are away, across restarts.
func (m *Manager) KeepLater(file string) error {
	l := &later{file: file, asked: map[string]time.Time{}, wake: make(chan struct{}, 1)}
	b, err := os.ReadFile(file)
	if err == nil {
		err = json.Unmarshal(b, l)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if l.Places == nil {
		l.Places = map[string][]string{}
	}
	m.mu.Lock()
	m.later = l
	m.mu.Unlock()
	return nil
}

func (m *Manager) laterKept() *later {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.later
}

func (l *later) saveLocked() error {
	b, err := json.Marshal(l)
	if err != nil {
		return err
	}
	return atomicfile.Save(l.file, b)
}

// change edits the waiting work and undoes the edit if it cannot be kept.
func (l *later) change(edit func([]laterWork) []laterWork) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	was := l.Work
	l.Work = edit(slices.Clone(was))
	if err := l.saveLocked(); err != nil {
		l.Work = was
		return err
	}
	select {
	case l.wake <- struct{}{}:
	default:
	}
	return nil
}

func (m *Manager) startLater(spec SpawnSpec) (AgentState, error) {
	l := m.laterKept()
	if l == nil {
		return AgentState{}, errors.New("control: work cannot wait here")
	}
	if strings.TrimSpace(spec.InitialPrompt) == "" && spec.End == "" {
		return AgentState{}, ErrEmptyPrompt
	}
	if !timers.Known(spec.Every) || spec.Every != "" && spec.Seconds <= 0 {
		return AgentState{}, fmt.Errorf("control: work can't come back every %q, only every %s, from a first time on", spec.Every, timers.Often)
	}
	now := time.Now()
	w := laterWork{Spec: spec, At: now}
	if spec.Seconds > 0 {
		w.Due = now.Add(time.Duration(min(spec.Seconds, 1<<30)) * time.Second)
		w.Spec.Every = timers.Settle(spec.Every, w.Due)
	}
	if spec.Key != "" { // asked again, its answer was lost
		if st, ok := m.started(spec.Key); ok {
			return st, nil
		}
	}
	l.mu.Lock()
	if i := slices.IndexFunc(l.Work, func(o laterWork) bool { return spec.Key != "" && o.Spec.Key == spec.Key }); i >= 0 {
		defer l.mu.Unlock()
		return m.laterState(l.Work[i]), nil
	}
	var at []string
	if m.isHere(spec.Machine) && !w.Due.IsZero() && spec.Cwd != "" {
		at = append(at, m.machine)
	}
	for machine, has := range l.Places {
		if spec.Machine != "" && !strings.EqualFold(machine, spec.Machine) || strings.EqualFold(machine, m.machine) {
			continue
		}
		there := slices.ContainsFunc(has, func(p string) bool { return SameName(p, spec.Project) })
		if there || spec.Machine != "" && (spec.Project == "" || spec.Cwd != "" || spec.NewProject || spec.End != "" || spec.Tell != "") {
			at = append(at, machine)
		}
	}
	l.mu.Unlock()
	if len(at) != 1 {
		slices.Sort(at)
		return AgentState{}, fmt.Errorf("%w: it could be on %q", ErrNotFound, at)
	}
	w.Spec.Kind, w.Spec.Machine, w.Spec.Seconds = "", at[0], 0
	if w.Spec.Key == "" {
		w.Spec.Key = NewKey()
	}
	if err := l.change(func(all []laterWork) []laterWork {
		for n := 1; w.ID == "" || slices.ContainsFunc(all, func(o laterWork) bool { return o.ID == w.ID }); n++ {
			w.ID = fmt.Sprintf("%s:l%d", m.machine, n)
		}
		if w.Spec.End != "" { // the last one asked for holds
			all = slices.DeleteFunc(all, func(o laterWork) bool {
				if o.Spec.Machine != w.Spec.Machine {
					return false
				}
				if o.Spec.End == "" { // it would start only to be stopped
					return w.Spec.End == EndStop && (w.Spec.Project == "" || About(w.Spec.Project, o.Spec.Project, o.Spec.Cwd))
				}
				return o.Spec.End == w.Spec.End && o.Spec.Project == w.Spec.Project
			})
		}
		return append(all, w)
	}); err != nil {
		return AgentState{}, err
	}
	return m.laterState(w), nil
}

// isHere tells whether a machine's name means this one.
func (m *Manager) isHere(name string) bool {
	return name == "" || strings.EqualFold(name, "local") || strings.EqualFold(name, m.machine)
}

func (m *Manager) laterState(w laterWork) AgentState {
	what, told := "starts", w.Spec.InitialPrompt
	if w.Spec.End != "" {
		what, told = w.Spec.End+"s who works there", w.Spec.End
	}
	if w.Spec.Tell != "" {
		what = "is told"
	}
	name := w.Spec.Name
	if name == "" {
		name = cmp.Or(w.Spec.Project, w.Spec.Machine)
	}
	when := "when " + w.Spec.Machine + " is back"
	if w.Told {
		when = "when " + w.Spec.Machine + " finds the project"
		if w.Cant {
			when = "as soon as it can, " + w.Spec.Machine + " could not start it yet"
		}
	}
	if w.Due.After(time.Now()) {
		at := "at " + clock(w.Due)
		if m.isHere(w.Spec.Machine) {
			when = at
		} else {
			when = at + ", if " + w.Spec.Machine + " is back by then"
		}
	} else if m.isHere(w.Spec.Machine) && !w.Told {
		when = "now"
	}
	when += timers.Then(w.Spec.Every)
	return AgentState{Kind: KindLater, ID: w.ID, Name: name, Project: w.Spec.Project, Runner: w.Spec.Runner, Machine: m.machine, Tell: w.Spec.Tell != "", Ends: w.Spec.End != "",
		Status: StatusWaiting, LastUserInput: told, FiresAt: w.Due, Every: w.Spec.Every, StartedAt: w.At, UpdatedAt: w.At, CurrentStep: what + " " + when}
}

// clock is a time as people say it.
func clock(t time.Time) string {
	if t = t.Local(); t.Format(time.DateOnly) == time.Now().Format(time.DateOnly) {
		return t.Format("15:04")
	}
	return t.Format("Mon 2 Jan 15:04")
}

func (m *Manager) laterStates() []AgentState {
	l := m.laterKept()
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []AgentState
	for _, w := range l.Work {
		out = append(out, m.laterState(w))
	}
	return out
}

// dropLater forgets the waiting work with this ID or name, or all of it.
func (m *Manager) dropLater(which string) (bool, error) {
	l := m.laterKept()
	if l == nil {
		return false, nil
	}
	was := false
	meant := func(w laterWork) bool {
		return w.Spec.End == "" && strings.EqualFold(which, "all") || w.ID == which || SameName(w.Spec.Name, which)
	}
	l.mu.Lock()
	was = slices.ContainsFunc(l.Work, meant)
	l.mu.Unlock()
	if !was {
		return false, nil
	}
	return true, l.change(func(all []laterWork) []laterWork { return slices.DeleteFunc(all, meant) })
}

// addLater adds to what waiting work is told.
func (m *Manager) addLater(id, prompt string) (bool, error) {
	l := m.laterKept()
	if l == nil {
		return false, nil
	}
	l.mu.Lock()
	i := slices.IndexFunc(l.Work, func(w laterWork) bool { return w.ID == id && w.Spec.End == "" })
	l.mu.Unlock()
	if i < 0 {
		return false, nil
	}
	found := false
	err := l.change(func(all []laterWork) []laterWork {
		for i := range all {
			if all[i].ID == id {
				all[i].Spec.InitialPrompt += "\n\n" + prompt
				found = true
			}
		}
		return all
	})
	return found, err
}

// NotTaken is work that waited for a machine which then did not take it.
type NotTaken struct {
	Machine, Name, Prompt string
	Err                   error
	Next                  time.Time // when it is tried again by itself, if ever
	Waits                 bool      // it starts by itself once its project is there
}

// Back is called while a machine answers. It learns what is on it, and hands
// over what waited for it. Work handed over twice starts once, by its key, so an
// answer lost on the way costs nothing.
func (m *Manager) Back(ctx context.Context, machine string, there *HTTPClient) (refused []NotTaken) {
	l := m.laterKept()
	if l == nil {
		return nil
	}
	l.turn.Lock()
	defer l.turn.Unlock()
	stays := map[string]bool{} // what is looked at again another time
	next := func() (laterWork, bool) {
		l.mu.Lock()
		defer l.mu.Unlock()
		i := slices.IndexFunc(l.Work, func(w laterWork) bool { return strings.EqualFold(w.Spec.Machine, machine) && !stays[w.ID] })
		if i < 0 {
			return laterWork{}, false
		}
		return l.Work[i], true
	}
	_, waits := next()
	l.mu.Lock()
	fresh := time.Since(l.asked[machine]) < placesEvery
	l.mu.Unlock()
	if fresh && !waits {
		return nil
	}
	ask, cancel := context.WithTimeout(ctx, 10*time.Second)
	projects, err := there.Projects(ask, "")
	cancel()
	if err != nil {
		return nil
	}
	names := make([]string, len(projects))
	for i, p := range projects {
		names[i] = p.Name
	}
	slices.Sort(names)
	l.mu.Lock()
	l.asked[machine] = time.Now()
	if had, ok := l.Places[machine]; !ok || !slices.Equal(had, names) {
		l.Places[machine] = names
		_ = l.saveLocked()
	}
	l.mu.Unlock()

	for ctx.Err() == nil {
		w, ok := next()
		if !ok {
			return refused
		}
		if l.letBe(w.ID) {
			stays[w.ID] = true
			continue
		}
		var err error
		var heard bool
		var next time.Time
		if w.Spec.End != "" {
			err = endThere(ctx, there, w)
		} else if w.Spec.Tell != "" {
			heard, err = tellThere(ctx, there, w)
		}
		if err == nil && !heard && w.Spec.End == "" {
			next, err = m.startThere(ctx, there, afterThem(ctx, there, w), projects)
		}
		if Unanswered(err) {
			return refused // away again
		}
		noFolder := errors.Is(err, ErrNoFolder) // its disk isn't in yet, or it moved
		if next.IsZero() && (noFolder || err != nil && w.Spec.End == "" && w.Spec.Tell == "" && !errors.Is(err, errFinal)) {
			if !noFolder {
				l.failed(w.ID)
			}
			// No reason to let go of what the user asked for. They hear it once.
			stays[w.ID] = true
			if !w.Told {
				_ = l.change(func(all []laterWork) []laterWork {
					for i := range all {
						if all[i].ID == w.ID {
							all[i].Told, all[i].Cant = true, !noFolder
						}
					}
					return all
				})
				refused = append(refused, NotTaken{machine, m.laterState(w).Name, m.laterState(w).LastUserInput, err, next, true})
			}
			continue
		}
		_ = l.change(func(all []laterWork) []laterWork {
			return slices.DeleteFunc(all, func(o laterWork) bool { return o.ID == w.ID })
		})
		if err != nil {
			refused = append(refused, NotTaken{machine, m.laterState(w).Name, m.laterState(w).LastUserInput, err, next, false})
		}
	}
	return refused
}

// endThere ends what the user wanted ended while the machine was away, but
// nothing that was started after they said it.
func endThere(ctx context.Context, there *HTTPClient, w laterWork) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	all, err := there.List(ctx)
	if err != nil {
		return err
	}
	for _, a := range all {
		said := w.Spec.Project
		if a.Kind == KindTimer || a.Ends || a.StartedAt.After(w.At) || said != "" && a.ID != said && !About(said, a.Project, a.Cwd) && !SameName(said, a.Name) {
			continue
		}
		if w.Spec.End == EndTurn {
			if a.Status == StatusWorking {
				err = there.Interrupt(ctx, a.ID)
			}
		} else {
			err = there.Stop(ctx, a.ID)
		}
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
	}
	return nil
}

// tellThere passes on what was said to somebody while their machine was away.
// With nobody there any more it is not heard, and is new work.
func tellThere(ctx context.Context, there *HTTPClient, w laterWork) (heard bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	all, err := there.List(ctx)
	if err != nil {
		return false, err
	}
	all = slices.DeleteFunc(all, func(a AgentState) bool { return a.Kind == KindTimer || a.Ends })
	hits := Meant(all, w.Spec.Project, false)
	if len(hits) > 1 {
		return false, fmt.Errorf("%d there could be meant", len(hits))
	}
	if len(hits) == 0 {
		return false, nil
	}
	_, err = there.Send(ctx, hits[0].ID, SendRequest{Prompt: w.Spec.InitialPrompt, Mode: w.Spec.Tell, Look: w.Spec.Look, Key: w.Spec.Key})
	if errors.Is(err, ErrNotFound) { // gone just now
		return false, nil
	}
	return err == nil, err
}

// afterThem is what was said to somebody who is gone by now, as work on what
// they made: their last result says where, and what is there already.
func afterThem(ctx context.Context, there *HTTPClient, w laterWork) laterWork {
	if w.Spec.Tell == "" || w.Spec.Cwd != "" {
		return w
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	all, err := there.ListCards(ctx, false)
	if err != nil {
		return w
	}
	var last WorkCard
	for _, c := range all {
		said := w.Spec.Project
		if c.AgentID == "" || c.Cwd == "" || said != "" && !c.Of(said) {
			continue
		}
		if last.Cwd != "" && last.Cwd != c.Cwd {
			return w // two places are not one thing
		}
		if last.Cwd == "" || c.CreatedAt.After(last.CreatedAt) {
			last = c
		}
	}
	if last.Cwd != "" {
		w.Spec.Name, w.Spec.Project, w.Spec.Cwd = cmp.Or(last.Name, last.Project), last.Project, last.Cwd
		w.Spec.Runner = cmp.Or(w.Spec.Runner, last.Runner)
		w.Spec.InitialPrompt = takeover(last, w.Spec.InitialPrompt)
	}
	return w
}

// startThere hands work over to the machine it is for. What comes back every day
// is not lost by one time that could not start: next says when it is tried again.
func (m *Manager) startThere(ctx context.Context, there *HTTPClient, w laterWork, projects []Project) (next time.Time, err error) {
	spec := w.Spec
	if spec.Cwd == "" && spec.Project == "" && spec.Tell != "" {
		return next, errors.New("nobody works there any more")
	}
	if spec.Cwd == "" && spec.Project != "" {
		i := slices.IndexFunc(projects, func(p Project) bool { return SameName(p.Name, spec.Project) })
		switch {
		case i >= 0:
			spec.Cwd = projects[i].Path
		case spec.NewProject:
			p, err := there.NewProject(ctx, "", FolderName(spec.Project))
			if err != nil {
				return next, err
			}
			spec.Cwd = p.Path
		default:
			return next, fmt.Errorf("it doesn't find the project %q: %w", spec.Project, ErrNoFolder)
		}
	}
	spec.NewProject, spec.Tell = false, ""
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	left := time.Until(w.Due)
	var missed error
	if left <= 0 && spec.Every != "" { // missed while it was off: once now, then at its own time again
		once := spec
		once.Every, once.Key = "", spec.Key+"-now"
		if _, missed = there.Spawn(ctx, once); Unanswered(missed) {
			return next, missed
		}
		next = timers.Next(w.Due, time.Now(), spec.Every)
		left = time.Until(next)
	}
	if left > 0 { // it waits there from now on
		spec.Kind, spec.Seconds = KindLater, int(max(left, 0)/time.Second)+1
	}
	st, err := there.Spawn(ctx, spec)
	if err == nil && spec.Kind != "" && (st.Kind != spec.Kind || (st.Every == "") != (spec.Every == "")) {
		_ = there.Stop(ctx, st.ID)
		err = fmt.Errorf("the Axon there is an older one, it can't start work at a set time%w", errFinal)
	}
	if err != nil {
		return time.Time{}, err
	}
	return next, missed
}

// lookEvery is how long a computer that slept can take to see that work is due.
const lookEvery = 30 * time.Second

// RunDue starts the work that waits for its time, each at its time, until ctx
// ends, and tells what could not start.
func (m *Manager) RunDue(ctx context.Context, tell func(NotTaken)) {
	for ctx.Err() == nil {
		for _, w := range m.StartDue(ctx) {
			tell(w)
		}
		l, wait := m.laterKept(), lookEvery
		var wake chan struct{}
		if l != nil {
			wake = l.wake
			l.mu.Lock()
			for _, w := range l.Work {
				if left := time.Until(w.Due); left > 0 && m.isHere(w.Spec.Machine) {
					wait = min(wait, left)
				}
			}
			l.mu.Unlock()
		}
		select {
		case <-ctx.Done():
		case <-wake:
		case <-time.After(wait):
		}
	}
}

// move has waiting work or a timer happen this long from now instead. What
// comes back every day and is wanted now comes back at its own time as well.
func (m *Manager) move(ctx context.Context, id string, in time.Duration) (AgentState, error) {
	if kept := m.timersKept(); kept != nil {
		if t, ok, err := kept.Move(ctx, id, in); ok || err != nil {
			return m.timerState(t), err
		}
	}
	l := m.laterKept()
	if l == nil {
		return AgentState{}, ErrNotFound
	}
	var moved *laterWork
	err := l.change(func(all []laterWork) []laterWork {
		for i := range all {
			w := &all[i]
			if w.ID != id || w.Spec.End != "" {
				continue
			}
			if in == 0 && w.Spec.Every != "" {
				once := *w
				once.ID, once.Spec.Every, once.Spec.Key = w.ID+"-now", "", NewKey()
				all = append(all, once)
				w = &all[len(all)-1]
			}
			w.Due, w.Told, w.Cant = time.Now().Add(in), false, false
			delete(l.tries, w.ID)
			w.Spec.Every = timers.Settle(w.Spec.Every, w.Due)
			got := *w
			moved = &got
			break
		}
		return all
	})
	if err != nil {
		return AgentState{}, err
	}
	if moved == nil {
		return AgentState{}, fmt.Errorf("%w: only what waits for its time can be moved", ErrNotFound)
	}
	return m.laterState(*moved), nil
}

// configureLater has waiting work done the way patch says once it starts.
func (m *Manager) configureLater(id string, patch ConfigPatch) (st AgentState, ok bool, err error) {
	l := m.laterKept()
	if l == nil {
		return st, false, nil
	}
	err = l.change(func(all []laterWork) []laterWork {
		for i := range all {
			w := &all[i]
			if w.ID != id || w.Spec.End != "" {
				continue
			}
			if patch.Model != nil {
				w.Spec.Model = *patch.Model
			}
			if patch.Mode != nil {
				w.Spec.Mode = *patch.Mode
			}
			if patch.NoReasoning != nil {
				w.Spec.NoReasoning = *patch.NoReasoning
			}
			if patch.ContextLimit != nil {
				w.Spec.ContextLimit = *patch.ContextLimit
			}
			st, ok = m.laterState(*w), true
		}
		return all
	})
	return st, ok, err
}

// StartDue starts the work whose time has come on this machine. A computer that
// slept through it starts it when it wakes.
func (m *Manager) StartDue(ctx context.Context) (refused []NotTaken) {
	l := m.laterKept()
	if l == nil {
		return nil
	}
	l.turn.Lock()
	defer l.turn.Unlock()
	l.mu.Lock()
	all := slices.Clone(l.Work)
	l.mu.Unlock()
	now := time.Now()
	for _, w := range all {
		if !m.isHere(w.Spec.Machine) || w.Due.After(now) || l.letBe(w.ID) {
			continue
		}
		once := w.Spec
		once.Every = ""
		_, err := m.Spawn(ctx, once)
		if ctx.Err() != nil {
			return refused
		}
		// Its disk may only not be in yet, or its worker be just updating: it stays
		// due. What comes back every day has its next time anyway.
		noFolder := errors.Is(err, ErrNoFolder)
		waits := noFolder || err != nil && w.Spec.Every == ""
		if waits && !noFolder {
			l.failed(w.ID)
		}
		if waits && w.Told {
			continue
		}
		var next time.Time
		_ = l.change(func(all []laterWork) []laterWork {
			i := slices.IndexFunc(all, func(o laterWork) bool { return o.ID == w.ID })
			if i >= 0 && waits {
				all[i].Told, all[i].Cant = true, !noFolder
			} else if i >= 0 && w.Spec.Every != "" {
				next = timers.Next(w.Due, now, w.Spec.Every)
				all[i].Due, all[i].Spec.Key, all[i].Told, all[i].Cant = next, NewKey(), false, false
			} else if i >= 0 {
				all = slices.Delete(all, i, i+1)
			}
			return all
		})
		if err != nil {
			refused = append(refused, NotTaken{m.machine, m.laterState(w).Name, w.Spec.InitialPrompt, err, next, waits})
		}
	}
	return refused
}

// started finds the agent work with this key already has.
func (m *Manager) started(key string) (AgentState, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, w := range m.workers {
		w.mu.Lock()
		st := w.state
		w.mu.Unlock()
		if st.Key == key {
			return st, true
		}
	}
	return AgentState{}, false
}

// NewKey marks work so that asking for it again does not start it again.
func NewKey() string { return rand.Text() }

// SameName compares names as they are said: "my shop" is my-shop and MyShop.
func SameName(a, b string) bool { return spoken(a) != "" && spoken(a) == spoken(b) }

// About tells whether work is about the project the user named. Its folder can
// be on a computer of another kind.
func About(said, project, cwd string) bool {
	cwd = strings.TrimRight(cwd, `/\`)
	return SameName(said, project) || SameName(said, cwd[strings.LastIndexAny(cwd, `/\`)+1:])
}

func spoken(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, letters.Lower(s))
}

// FolderName is the folder a project gets that was named out loud.
func FolderName(s string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}), "-")
}
