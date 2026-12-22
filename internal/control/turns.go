package control

import (
	"context"
	"path/filepath"
	"slices"
	"time"
)

// folder is a place where work is done, by one job at a time: two at once would
// write over each other, and nobody could say or take back what one of them did.
type folder struct {
	job   string // whose turn it is: the agent, or for a checker the one it checks
	name  string // what the user calls that agent
	atIt  int    // how many of the job's agents work there right now
	queue []*managedWorker
}

const folderLook = 200 * time.Millisecond

func jobOf(st AgentState) string {
	if st.For != "" {
		return st.For
	}
	return st.ID
}

// folderOf is where st works, or "" if that is no place to take turns.
func (m *Manager) folderOf(st AgentState) string {
	m.mu.RLock()
	copies, find := m.copies, m.workDir
	m.mu.RUnlock()
	dir := st.Cwd
	if find != nil {
		dir = find(st)
	}
	if dir == "" || copies != nil && copies.Shared(dir) {
		return ""
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	return filepath.Clean(dir)
}

// taken is who else has the folder, or "". Checked work keeps it from its first
// step to its end. Call it with foldersMu held.
func (m *Manager) taken(f *folder, job string) string {
	if f == nil || f.job == "" || f.job == job {
		return ""
	}
	if f.atIt == 0 {
		m.mu.RLock()
		working := m.working
		m.mu.RUnlock()
		if working == nil || !working(f.job) {
			return ""
		}
	}
	return f.name
}

// waitsFor is whose work has to end before st can start, or "".
func (m *Manager) waitsFor(st AgentState) string {
	dir := m.folderOf(st)
	m.foldersMu.Lock()
	defer m.foldersMu.Unlock()
	return m.taken(m.folders[dir], jobOf(st))
}

// takeTurn waits until nobody else works in the folder of w, first come first
// served. leave gives the folder back.
func (m *Manager) takeTurn(ctx context.Context, w *managedWorker) (leave func(), err error) {
	w.mu.Lock()
	st := w.state
	w.mu.Unlock()
	dir, job := m.folderOf(st), jobOf(st)
	if dir == "" {
		return func() {}, nil
	}
	m.foldersMu.Lock()
	defer m.foldersMu.Unlock()
	f := m.folders[dir]
	if f == nil {
		f = &folder{}
		if m.folders == nil {
			m.folders = map[string]*folder{}
		}
		m.folders[dir] = f
	}
	f.queue = append(f.queue, w)
	defer func() { f.queue = slices.DeleteFunc(f.queue, func(o *managedWorker) bool { return o == w }) }()
	waited := false
	for {
		who := m.taken(f, job)
		if who == "" && (f.job == job || f.queue[0] == w) {
			break
		}
		if who == "" {
			who = "the work before it"
		}
		m.foldersMu.Unlock()
		waited = true
		w.mu.Lock()
		w.state.CurrentStep = "waiting for " + who + " to finish there"
		w.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-time.After(folderLook):
		}
		m.foldersMu.Lock()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	if f.job != job {
		f.job, f.name = job, st.Name
	}
	f.atIt++
	if waited {
		w.mu.Lock()
		w.state.CurrentStep, w.state.UpdatedAt = "thinking", time.Now()
		w.mu.Unlock()
	}
	return func() {
		m.foldersMu.Lock()
		f.atIt--
		m.foldersMu.Unlock()
	}, nil
}
