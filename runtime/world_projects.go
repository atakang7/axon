package axon

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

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
		p.readGit(gitDir)
	}
	if p.Active.IsZero() {
		p.Active = latestMtime(dir)
	}

	p.readPackageJSON()
	p.readManifests()
	p.readDomains()
	p.readReadme()
	p.Summary = clip(p.Summary, 200)
	return p
}

func (p *Project) readGit(gitDir string) {
	p.Remote = gitRemote(gitDir)
	p.Branch = gitBranch(gitDir)
	p.Active = reflogTime(filepath.Join(gitDir, "logs", "HEAD"))
	if p.Remote != "" {
		p.addName(lastSegment(p.Remote), "remote")
	}
}

func (p *Project) readPackageJSON() {
	b, err := os.ReadFile(filepath.Join(p.Path, "package.json"))
	if err != nil {
		return
	}
	var pkg struct {
		Name         string            `json:"name"`
		Description  string            `json:"description"`
		Homepage     string            `json:"homepage"`
		Dependencies map[string]string `json:"dependencies"`
		DevDeps      map[string]string `json:"devDependencies"`
	}
	if json.Unmarshal(b, &pkg) != nil {
		return
	}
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

// readManifests takes names and stack from the manifests of other languages.
func (p *Project) readManifests() {
	if line := firstLineWith(filepath.Join(p.Path, "go.mod"), "module "); line != "" {
		mod := strings.TrimSpace(strings.TrimPrefix(line, "module "))
		if regexp.MustCompile(`/v\d+$`).MatchString(mod) {
			mod = mod[:strings.LastIndex(mod, "/")]
		}
		p.addName(lastSegment(mod), "module")
		p.Stack = append(p.Stack, "go")
	}
	for _, f := range []string{"Cargo.toml", "pyproject.toml"} {
		if m := tomlName.FindStringSubmatch(readHead(filepath.Join(p.Path, f), 4096)); m != nil {
			p.addName(m[1], "package")
		}
	}
	for file, tech := range map[string]string{"Cargo.toml": "rust", "pyproject.toml": "python", "requirements.txt": "python", "Dockerfile": "docker", "pom.xml": "java", "build.gradle": "java"} {
		if fileExists(filepath.Join(p.Path, file)) && !hasString(p.Stack, tech) {
			p.Stack = append(p.Stack, tech)
		}
	}
}

func (p *Project) readDomains() {
	for _, f := range []string{"CNAME", filepath.Join("public", "CNAME"), filepath.Join("static", "CNAME")} {
		p.addDomain(strings.TrimSpace(readHead(filepath.Join(p.Path, f), 256)))
	}
	for _, f := range []string{"astro.config.mjs", "astro.config.ts", "astro.config.js", "docusaurus.config.js", "hugo.toml", "config.toml", "_config.yml"} {
		if m := siteRe.FindStringSubmatch(readHead(filepath.Join(p.Path, f), 16384)); m != nil {
			p.addDomain(m[1])
		}
	}
	for _, d := range p.Domains {
		p.addName(d, "domain")
	}
}

func (p *Project) readReadme() {
	for _, f := range []string{"README.md", "readme.md", "Readme.md", "README"} {
		if text := readHead(filepath.Join(p.Path, f), 8192); text != "" {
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
