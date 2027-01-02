package axon

// The world index: what exists on the user's machine, derived from the files
// themselves rather than remembered. Projects come from the project roots
// (world_projects.go), episodes from axon's own session files
// (world_episodes.go). Nothing here is a source of truth; it is a cache that
// can be deleted and rebuilt. Memory (memory_record.go) holds only what this
// cannot derive, such as a nickname the user gave a project.

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/atakang7/axon/v2/runtime/internal/datadir"
)

// WorldSettings says where the world index looks.
type WorldSettings struct {
	// Roots are directories whose children are projects. Default ~/projects.
	Roots []string `yaml:"roots"`
	// Sessions are extra session directories. The data dir's sessions and
	// each project's .standard-ui/axon/sessions are always read.
	Sessions []string `yaml:"sessions"`
	// Cache is the episode cache file. Default <data dir>/world-cache.json.
	Cache string `yaml:"cache"`
}

// World is the derived index.
type World struct {
	BuiltAt  time.Time  `json:"built_at"`
	Projects []*Project `json:"projects"`
	Episodes []*Episode `json:"episodes"`
}

// Name is one form a thing is known by, and where that form came from.
type Name struct {
	Form   string `json:"form"`
	Source string `json:"source"` // dir | package | module | readme | remote | domain
}

// Project is a directory the user works in.
type Project struct {
	ID      string    `json:"id"`
	Path    string    `json:"path"`
	Names   []Name    `json:"names"`
	Summary string    `json:"summary,omitempty"`
	Stack   []string  `json:"stack,omitempty"`
	Remote  string    `json:"remote,omitempty"` // host/owner/repo
	Branch  string    `json:"branch,omitempty"`
	Domains []string  `json:"domains,omitempty"`
	Active  time.Time `json:"active"` // last HEAD move (reflog), else mtime
	// LastSession is when an axon session in this project last changed.
	LastSession time.Time `json:"last_session,omitempty"`
	// SameRepo lists other projects with the same remote (copies, worktrees).
	SameRepo []string `json:"same_repo,omitempty"`
}

// BuildWorld scans the roots and session directories. dataDir is axon's data
// directory (sessions live under it).
func BuildWorld(ws WorldSettings, dataDir string) (*World, error) {
	roots := ws.Roots
	if len(roots) == 0 {
		roots = []string{filepath.Join(datadir.Home(), "projects")}
	}
	w := &World{BuiltAt: time.Now()}
	seen := map[string]bool{}
	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			p := scanProject(filepath.Join(root, e.Name()))
			if p == nil {
				continue
			}
			id := "project:" + strings.ToLower(e.Name())
			for n := 2; seen[id]; n++ {
				id = fmt.Sprintf("project:%s-%d", strings.ToLower(e.Name()), n)
			}
			seen[id] = true
			p.ID = id
			w.Projects = append(w.Projects, p)
		}
	}
	linkSameRepo(w.Projects)

	dirs := []string{filepath.Join(dataDir, "sessions")}
	dirs = append(dirs, ws.Sessions...)
	for _, p := range w.Projects {
		dirs = append(dirs, filepath.Join(p.Path, ".standard-ui", "axon", "sessions"))
	}
	cache := ws.Cache
	if cache == "" {
		cache = filepath.Join(dataDir, "world-cache.json")
	}
	eps, err := loadEpisodes(dirs, cache)
	if err != nil {
		return nil, err
	}
	for _, e := range eps {
		e.Project = w.projectFor(e.Cwd)
		if p := w.Project(e.Project); p != nil && e.Ended.After(p.LastSession) {
			p.LastSession = e.Ended
		}
	}
	sort.Slice(eps, func(i, j int) bool { return eps[i].Ended.After(eps[j].Ended) })
	w.Episodes = eps
	return w, nil
}

// projectFor returns the project whose path is the longest prefix of cwd.
func (w *World) projectFor(cwd string) string {
	c := strings.ToLower(filepath.Clean(cwd))
	best, bestLen := "", 0
	for _, p := range w.Projects {
		pp := strings.ToLower(filepath.Clean(p.Path))
		if (c == pp || strings.HasPrefix(c, pp+string(filepath.Separator))) && len(pp) > bestLen {
			best, bestLen = p.ID, len(pp)
		}
	}
	if best != "" || fileExists(cwd) {
		return best
	}
	// The directory is gone: the project probably moved (~/x → ~/projects/x).
	// Link by the nearest path component that names exactly one project dir.
	for dir := filepath.Clean(cwd); filepath.Dir(dir) != dir; dir = filepath.Dir(dir) {
		var hit []string
		for _, p := range w.Projects {
			if strings.EqualFold(filepath.Base(p.Path), filepath.Base(dir)) {
				hit = append(hit, p.ID)
			}
		}
		if len(hit) == 1 {
			return hit[0]
		}
	}
	return ""
}

// ---------------------------------------------------------------------------
// Lookup and cards
// ---------------------------------------------------------------------------

// Project returns the project with id, or nil.
func (w *World) Project(id string) *Project {
	for _, p := range w.Projects {
		if p.ID == id {
			return p
		}
	}
	return nil
}

// Match is a project a query may refer to, with a crude lexical score. The
// real resolver (context assembly) adds memory, recency and focus.
type Match struct {
	Project *Project
	Score   float64
	By      Name
}

// Find scores projects by how well query matches one of their names.
func (w *World) Find(query string) []Match {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil
	}
	var out []Match
	for _, p := range w.Projects {
		var best Match
		for _, n := range p.Names {
			f := strings.ToLower(n.Form)
			s := 0.0
			switch {
			case f == q:
				s = 1
			case strings.HasPrefix(f, q):
				s = 0.6 + 0.3*float64(len(q))/float64(len(f))
			case strings.Contains(f, q):
				s = 0.4 + 0.3*float64(len(q))/float64(len(f))
			}
			if s > best.Score {
				best = Match{Project: p, Score: s, By: n}
			}
		}
		if best.Score > 0 {
			out = append(out, best)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].Project.Active.After(out[j].Project.Active)
	})
	return out
}

// Card renders a project as a compact block for a model's context.
func (w *World) Card(id string, episodes int) string {
	p := w.Project(id)
	if p == nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s\n", p.ID, p.Path)
	var parts []string
	for _, n := range p.Names {
		parts = append(parts, fmt.Sprintf("%s (%s)", n.Form, n.Source))
	}
	fmt.Fprintf(&b, "  names: %s\n", strings.Join(parts, ", "))
	if p.Summary != "" {
		fmt.Fprintf(&b, "  what: %s\n", p.Summary)
	}
	if len(p.Stack) > 0 {
		fmt.Fprintf(&b, "  stack: %s\n", strings.Join(p.Stack, ", "))
	}
	if p.Remote != "" {
		fmt.Fprintf(&b, "  repo: %s", p.Remote)
		if p.Branch != "" {
			fmt.Fprintf(&b, " @%s", p.Branch)
		}
		b.WriteString("\n")
	}
	if len(p.Domains) > 0 {
		fmt.Fprintf(&b, "  serves: %s\n", strings.Join(p.Domains, ", "))
	}
	if len(p.SameRepo) > 0 {
		fmt.Fprintf(&b, "  same repo as: %s\n", strings.Join(p.SameRepo, ", "))
	}
	if !p.Active.IsZero() || !p.LastSession.IsZero() {
		b.WriteString(" ")
		if !p.Active.IsZero() {
			fmt.Fprintf(&b, " git active: %s", p.Active.Format("2006-01-02"))
		}
		if !p.LastSession.IsZero() {
			fmt.Fprintf(&b, " last session: %s", p.LastSession.Format("2006-01-02"))
		}
		b.WriteString("\n")
	}
	for _, e := range w.EpisodesFor(id, episodes) {
		what := e.Title
		if what == "" {
			what = e.First
		}
		fmt.Fprintf(&b, "  %s: %q (%d turns", e.Ended.Format("01-02"), clip(what, 80), e.Turns)
		if len(e.Edited) > 0 {
			shown := e.Edited
			if len(shown) > 4 {
				shown = shown[:4]
			}
			fmt.Fprintf(&b, ", edited %s", strings.Join(shown, ", "))
			if len(e.Edited) > 4 {
				fmt.Fprintf(&b, " +%d", len(e.Edited)-4)
			}
		}
		b.WriteString(")\n")
	}
	return b.String()
}

func lastSegment(s string) string {
	s = strings.TrimSuffix(s, "/")
	if i := strings.LastIndex(s, "/"); i >= 0 {
		return s[i+1:]
	}
	return s
}

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}

// DataDir is axon's data directory for these settings (sessions live under it).
func DataDir(s Settings) string { return s.Session.dataDir() }
