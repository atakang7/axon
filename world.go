package axon

// The world index: what exists on the user's machine, derived from the files
// themselves rather than remembered. Projects come from the project roots
// (git config, manifests, README, CNAME), episodes from axon's own session
// files. Nothing here is a source of truth; it is a cache that can be deleted
// and rebuilt. Memory (memory_track.go) holds only what this cannot derive,
// such as a nickname the user gave a project.

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/home"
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

// Episode is one axon session: what was done where.
type Episode struct {
	File    string    `json:"file"`
	Cwd     string    `json:"cwd"`
	Project string    `json:"project,omitempty"`
	Title   string    `json:"title,omitempty"`
	First   string    `json:"first,omitempty"` // first user message, trimmed
	Started time.Time `json:"started"`
	Ended   time.Time `json:"ended"`
	Turns   int       `json:"turns"`
	Edited  []string  `json:"edited,omitempty"`
}

// BuildWorld scans the roots and session directories. dataDir is axon's data
// directory (sessions live under it).
func BuildWorld(ws WorldSettings, dataDir string) (*World, error) {
	roots := ws.Roots
	if len(roots) == 0 {
		roots = []string{filepath.Join(home.Dir(), "projects")}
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

// ---------------------------------------------------------------------------
// Projects
// ---------------------------------------------------------------------------

var manifests = []string{"package.json", "go.mod", "Cargo.toml", "pyproject.toml", "requirements.txt", "pom.xml", "build.gradle", "Gemfile", "composer.json", "deno.json"}

func scanProject(dir string) *Project {
	gitDir := resolveGitDir(dir)
	hasManifest := false
	for _, m := range manifests {
		if fileExists(filepath.Join(dir, m)) {
			hasManifest = true
			break
		}
	}
	if gitDir == "" && !hasManifest {
		return nil
	}
	p := &Project{Path: dir}
	p.addName(filepath.Base(dir), "dir")

	if gitDir != "" {
		p.Remote = gitRemote(gitDir)
		p.Branch = gitBranch(gitDir)
		p.Active = reflogTime(filepath.Join(gitDir, "logs", "HEAD"))
		if p.Remote != "" {
			p.addName(lastSegment(p.Remote), "remote")
		}
	}
	if p.Active.IsZero() {
		p.Active = latestMtime(dir)
	}

	if b, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil {
		var pkg struct {
			Name         string            `json:"name"`
			Description  string            `json:"description"`
			Homepage     string            `json:"homepage"`
			Dependencies map[string]string `json:"dependencies"`
			DevDeps      map[string]string `json:"devDependencies"`
		}
		if json.Unmarshal(b, &pkg) == nil {
			if pkg.Name != "" {
				p.addName(lastSegment(pkg.Name), "package")
			}
			p.Summary = pkg.Description
			p.addDomain(pkg.Homepage)
			p.Stack = append(p.Stack, "node")
			for _, fw := range []string{"next", "astro", "react", "vue", "svelte", "electron", "express", "vite"} {
				if _, ok := pkg.Dependencies[fw]; ok {
					p.Stack = append(p.Stack, fw)
				} else if _, ok := pkg.DevDeps[fw]; ok {
					p.Stack = append(p.Stack, fw)
				}
			}
		}
	}
	if line := firstLineWith(filepath.Join(dir, "go.mod"), "module "); line != "" {
		mod := strings.TrimSpace(strings.TrimPrefix(line, "module "))
		if regexp.MustCompile(`/v\d+$`).MatchString(mod) {
			mod = mod[:strings.LastIndex(mod, "/")]
		}
		p.addName(lastSegment(mod), "module")
		p.Stack = append(p.Stack, "go")
	}
	for _, f := range []string{"Cargo.toml", "pyproject.toml"} {
		if m := tomlName.FindStringSubmatch(readHead(filepath.Join(dir, f), 4096)); m != nil {
			p.addName(m[1], "package")
		}
	}
	for file, tech := range map[string]string{"Cargo.toml": "rust", "pyproject.toml": "python", "requirements.txt": "python", "Dockerfile": "docker", "pom.xml": "java", "build.gradle": "java"} {
		if fileExists(filepath.Join(dir, file)) && !hasString(p.Stack, tech) {
			p.Stack = append(p.Stack, tech)
		}
	}

	for _, f := range []string{"CNAME", filepath.Join("public", "CNAME"), filepath.Join("static", "CNAME")} {
		p.addDomain(strings.TrimSpace(readHead(filepath.Join(dir, f), 256)))
	}
	for _, f := range []string{"astro.config.mjs", "astro.config.ts", "astro.config.js", "docusaurus.config.js", "hugo.toml", "config.toml", "_config.yml"} {
		if m := siteRe.FindStringSubmatch(readHead(filepath.Join(dir, f), 16384)); m != nil {
			p.addDomain(m[1])
		}
	}
	for _, d := range p.Domains {
		p.addName(d, "domain")
	}

	for _, f := range []string{"README.md", "readme.md", "Readme.md", "README"} {
		if text := readHead(filepath.Join(dir, f), 8192); text != "" {
			title, para := readmeTitle(text)
			if title != "" {
				p.addName(title, "readme")
			}
			if p.Summary == "" {
				p.Summary = para
			}
			break
		}
	}
	p.Summary = clip(p.Summary, 200)
	return p
}

var (
	tomlName = regexp.MustCompile(`(?m)^name\s*=\s*"([^"]+)"`)
	siteRe   = regexp.MustCompile(`(?m)(?:site|url|baseURL|baseurl)\s*[:=]\s*['"](https?://[^'"]+)['"]`)
	h1HTML   = regexp.MustCompile(`(?is)<h1[^>]*>(.*?)</h1>`)
	tagRe    = regexp.MustCompile(`<[^>]+>`)
	mdLinkRe = regexp.MustCompile(`!?\[([^\]]*)\]\([^)]*\)`)
)

// readmeTitle returns the README's first heading and first prose paragraph.
func readmeTitle(text string) (title, para string) {
	if m := h1HTML.FindStringSubmatch(text); m != nil {
		title = strings.TrimSpace(tagRe.ReplaceAllString(m[1], ""))
	}
	inCode := false
	for _, line := range strings.Split(text, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "```") {
			inCode = !inCode
			continue
		}
		if inCode || t == "" {
			continue
		}
		if title == "" && strings.HasPrefix(t, "# ") {
			title = strings.TrimSpace(strings.TrimPrefix(t, "# "))
			continue
		}
		if para != "" || strings.ContainsAny(t[:1], "#<![|>-*=`_") {
			continue
		}
		t = strings.TrimSpace(mdLinkRe.ReplaceAllString(t, "$1"))
		if utf8.RuneCountInString(t) >= 20 {
			para = strings.ReplaceAll(t, "**", "")
		}
	}
	title = strings.Trim(mdLinkRe.ReplaceAllString(title, "$1"), " *`")
	if utf8.RuneCountInString(title) > 60 {
		title = ""
	}
	return title, para
}

func (p *Project) addName(form, source string) {
	form = strings.TrimSpace(form)
	if form == "" {
		return
	}
	for i, n := range p.Names {
		if strings.EqualFold(n.Form, form) {
			if !hasString(strings.Split(n.Source, ","), source) {
				p.Names[i].Source += "," + source
			}
			return
		}
	}
	p.Names = append(p.Names, Name{Form: form, Source: source})
}

func (p *Project) addDomain(u string) {
	u = strings.TrimSpace(u)
	u = strings.TrimPrefix(strings.TrimPrefix(u, "https://"), "http://")
	u = strings.TrimPrefix(u, "www.")
	if i := strings.IndexAny(u, "/?#"); i >= 0 {
		u = u[:i]
	}
	if u == "" || !strings.Contains(u, ".") || strings.Contains(u, " ") || strings.HasPrefix(u, "localhost") || hasString(p.Domains, u) {
		return
	}
	p.Domains = append(p.Domains, strings.ToLower(u))
}

// resolveGitDir returns the git directory of dir, following a .git file
// (worktrees, submodules), or "".
func resolveGitDir(dir string) string {
	g := filepath.Join(dir, ".git")
	st, err := os.Stat(g)
	if err != nil {
		return ""
	}
	if st.IsDir() {
		return g
	}
	line := firstLineWith(g, "gitdir:")
	if line == "" {
		return ""
	}
	gd := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
	if !filepath.IsAbs(gd) {
		gd = filepath.Join(dir, gd)
	}
	return gd
}

// gitRemote reads origin's url (or the first remote's) from the git config,
// normalized to host/owner/repo.
func gitRemote(gitDir string) string {
	f, err := os.Open(filepath.Join(gitDir, "config"))
	if err != nil {
		// Worktrees keep the config in the common dir.
		if c := strings.TrimSpace(readHead(filepath.Join(gitDir, "commondir"), 512)); c != "" {
			if !filepath.IsAbs(c) {
				c = filepath.Join(gitDir, c)
			}
			return gitRemote(c)
		}
		return ""
	}
	defer f.Close()
	var section, first, origin string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		t := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(t, "[") {
			section = t
			continue
		}
		if !strings.HasPrefix(section, "[remote ") {
			continue
		}
		k, v, ok := strings.Cut(t, "=")
		if !ok || strings.TrimSpace(k) != "url" {
			continue
		}
		v = normRemote(strings.TrimSpace(v))
		if first == "" {
			first = v
		}
		if section == `[remote "origin"]` {
			origin = v
		}
	}
	if origin != "" {
		return origin
	}
	return first
}

func normRemote(u string) string {
	u = strings.TrimSuffix(strings.TrimSuffix(u, "/"), ".git")
	if i := strings.Index(u, "://"); i >= 0 {
		u = u[i+3:]
		if at := strings.Index(u, "@"); at >= 0 && at < strings.Index(u+"/", "/") {
			u = u[at+1:]
		}
	} else if at := strings.Index(u, "@"); at >= 0 { // git@host:owner/repo
		u = strings.Replace(u[at+1:], ":", "/", 1)
	}
	return u
}

func gitBranch(gitDir string) string {
	head := strings.TrimSpace(readHead(filepath.Join(gitDir, "HEAD"), 256))
	if b, ok := strings.CutPrefix(head, "ref: refs/heads/"); ok {
		return b
	}
	if len(head) >= 7 {
		return head[:7] // detached
	}
	return ""
}

func linkSameRepo(ps []*Project) {
	by := map[string][]*Project{}
	for _, p := range ps {
		if p.Remote != "" {
			k := strings.ToLower(p.Remote)
			by[k] = append(by[k], p)
		}
	}
	for _, group := range by {
		for _, p := range group {
			for _, q := range group {
				if p != q {
					p.SameRepo = append(p.SameRepo, q.ID)
				}
			}
		}
	}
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
// Episodes
// ---------------------------------------------------------------------------

type episodeCache struct {
	Files map[string]cachedEpisode `json:"files"`
}

type cachedEpisode struct {
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mod_time"`
	Episode *Episode  `json:"episode"` // nil: not a session file
}

// loadEpisodes reads every session file in dirs, reusing the cache for files
// whose size and mtime are unchanged (the session files run to tens of MB).
func loadEpisodes(dirs []string, cachePath string) ([]*Episode, error) {
	var cache episodeCache
	if b, err := os.ReadFile(cachePath); err == nil {
		_ = json.Unmarshal(b, &cache)
	}
	if cache.Files == nil {
		cache.Files = map[string]cachedEpisode{}
	}
	next := map[string]cachedEpisode{}
	var out []*Episode
	done := map[string]bool{}
	for _, dir := range dirs {
		files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
		for _, f := range files {
			key := strings.ToLower(filepath.Clean(f))
			if done[key] || strings.HasSuffix(f, ".meta.json") {
				continue
			}
			done[key] = true
			st, err := os.Stat(f)
			if err != nil {
				continue
			}
			c, ok := cache.Files[key]
			if !ok || c.Size != st.Size() || !c.ModTime.Equal(st.ModTime()) {
				c = cachedEpisode{Size: st.Size(), ModTime: st.ModTime(), Episode: readEpisode(f, st.ModTime())}
			}
			next[key] = c
			if c.Episode != nil {
				out = append(out, c.Episode)
			}
		}
	}
	if b, err := json.Marshal(episodeCache{Files: next}); err == nil {
		_ = os.MkdirAll(filepath.Dir(cachePath), 0o755)
		_ = os.WriteFile(cachePath, b, 0o644)
	}
	return out, nil
}

func readEpisode(path string, mtime time.Time) *Episode {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var s struct {
		Cwd       string    `json:"cwd"`
		Title     string    `json:"title"`
		StartedAt time.Time `json:"started_at"`
		Turn      int       `json:"turn"`
		Messages  []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
		Edits []struct {
			Path string `json:"path"`
		} `json:"edits"`
	}
	if json.NewDecoder(bufio.NewReaderSize(f, 1<<16)).Decode(&s) != nil || s.Cwd == "" {
		return nil
	}
	e := &Episode{File: path, Cwd: s.Cwd, Title: strings.ToValidUTF8(s.Title, ""), Started: s.StartedAt, Ended: mtime, Turns: s.Turn}
	for _, m := range s.Messages {
		if m.Role != "user" {
			continue
		}
		if t := cleanUserText(m.Content); t != "" {
			e.First = clip(t, 160)
			break
		}
	}
	for _, ed := range s.Edits {
		rel := ed.Path
		if r, err := filepath.Rel(s.Cwd, ed.Path); err == nil && !strings.HasPrefix(r, "..") {
			rel = filepath.ToSlash(r)
		}
		if !hasString(e.Edited, rel) {
			e.Edited = append(e.Edited, rel)
		}
	}
	return e
}

// injectedBlock matches context axon puts into user messages (<AXON_MEMORY>,
// <context>, ...): it is not what the user said.
var injectedBlock = regexp.MustCompile(`(?s)<([A-Za-z_][A-Za-z0-9_-]*)>.*?</([A-Za-z_][A-Za-z0-9_-]*)>`)

func cleanUserText(s string) string {
	s = injectedBlock.ReplaceAllStringFunc(s, func(m string) string {
		sub := injectedBlock.FindStringSubmatch(m)
		if sub[1] == sub[2] {
			return " "
		}
		return m
	})
	return strings.Join(strings.Fields(s), " ")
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

// Trivial reports an episode that did nothing worth recalling: a short
// exchange that edited no file (smoke tests, "reply with OK").
func (e *Episode) Trivial() bool { return len(e.Edited) == 0 && e.Turns <= 3 }

// EpisodesFor returns the newest n non-trivial episodes of a project.
func (w *World) EpisodesFor(id string, n int) []*Episode {
	var out []*Episode
	for _, e := range w.Episodes {
		if e.Project == id && !e.Trivial() {
			out = append(out, e)
			if len(out) == n {
				break
			}
		}
	}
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

// ---------------------------------------------------------------------------
// Small file helpers
// ---------------------------------------------------------------------------

func readHead(p string, n int) string {
	f, err := os.Open(p)
	if err != nil {
		return ""
	}
	defer f.Close()
	buf := make([]byte, n)
	k, _ := f.Read(buf)
	return strings.ToValidUTF8(string(buf[:k]), "")
}

func firstLineWith(p, prefix string) string {
	for _, line := range strings.Split(readHead(p, 4096), "\n") {
		if t := strings.TrimSpace(line); strings.HasPrefix(t, prefix) {
			return t
		}
	}
	return ""
}

// reflogTime is the time of the last HEAD move in a reflog that is not a
// clone (a fresh clone says nothing about work). Lines end
// "<name> <email> <unix> <tz>	<message>".
func reflogTime(path string) time.Time {
	b, err := os.ReadFile(path)
	if err != nil {
		return time.Time{}
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		head, msg, _ := strings.Cut(lines[i], "\t")
		if strings.HasPrefix(msg, "clone:") {
			continue
		}
		f := strings.Fields(head)
		if len(f) < 2 {
			continue
		}
		var sec int64
		if _, err := fmt.Sscan(f[len(f)-2], &sec); err == nil {
			return time.Unix(sec, 0)
		}
	}
	return time.Time{}
}

func latestMtime(paths ...string) time.Time {
	var t time.Time
	for _, p := range paths {
		if st, err := os.Stat(p); err == nil && st.ModTime().After(t) {
			t = st.ModTime()
		}
	}
	return t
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

// ProjectAt is what the project in a folder looks like from outside.
func ProjectAt(at string) control.Project {
	p := control.Project{Name: filepath.Base(at), Path: at, Updated: latestMtime(at)}
	if known := scanProject(at); known != nil {
		p.Branch, p.Stack, p.Updated = known.Branch, known.Stack, known.Active
		// What was staged is newer than the last commit.
		if t := latestMtime(filepath.Join(resolveGitDir(at), "index")); known.Branch != "" && t.After(p.Updated) {
			p.Updated = t
		}
	}
	return p
}

// DataDir is axon's data directory for these settings (sessions live under it).
func DataDir(s Settings) string { return s.Session.dataDir() }
