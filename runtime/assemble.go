package axon

// Context assembly: the read path of ORCHESTRATOR.md rule 2. Before the model
// sees a message, code resolves what it refers to (projects, by name, URL,
// path, the user's own names in memory, or the conversation's focus), loads
// the user's standards for that kind of task, and the recent episodes on what
// was resolved. No model call. A message that resolves to nothing loads
// nothing (rule 5, proportion).

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"os/exec"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Assembler holds what the read path reads: the world index and memory.
type Assembler struct {
	World *World
	Mem   *MemoryStore // may be nil
	// Git, when set, adds the uncommitted files of a resolved project
	// (one `git status`, ~20-60 ms).
	Git bool
	// Budget is the block's size cap in tokens (about 4 chars each); 0 = 1500.
	Budget int
	Now    func() time.Time

	mu    sync.Mutex
	forms []form // index of World's names, built once
	of    *World
}

// Turn is what the assembler sees of a request.
type Turn struct {
	Message string
	// Focus is the entities of the last turns, newest first: what "it" and
	// "the app" mean.
	Focus []string
}

// Candidate is one entity a mention may mean.
type Candidate struct {
	Entity string  // project:<id>
	Score  float64 // match × recency, 0..1
	Share  float64 // of the mention's candidates, after sharpening
	By     string  // what matched: "name standard-ui (dir)", "url atakangul.com", ...
	Copies []string
}

// Ref is a mention in the message and what it may mean, best first.
type Ref struct {
	Mention    string
	Candidates []Candidate
}

// Confident reports a mention whose best reading is clear enough to act on.
func (r Ref) Confident() bool {
	return len(r.Candidates) > 0 && r.Candidates[0].Share >= 0.7 && r.Candidates[0].Score >= 0.6
}

// Assembly is the assembled context and how it was found.
type Assembly struct {
	Refs      []Ref
	Task      []string // task classes detected: ui, fix, deploy, ...
	Standards []*MemoryRecord
	Recent    []string
	Block     string
	Took      time.Duration
}

// Resolved returns the best entity of each mention.
func (a Assembly) Resolved() []string {
	var out []string
	for _, r := range a.Refs {
		if len(r.Candidates) > 0 {
			out = append(out, r.Candidates[0].Entity)
		}
	}
	return out
}

// taskClasses map words in a message (or a resolved project's stack) to the
// kind of task, which is what applies_when talks about.
var taskClasses = map[string][]string{
	"ui":     {"color", "colors", "colour", "css", "style", "styles", "styling", "layout", "design", "ui", "ux", "font", "fonts", "theme", "responsive", "mobile", "ugly", "looks", "look", "visual", "visuals", "pixel", "spacing", "renk", "renkler", "tasarim", "gorunum", "homepage", "thumbnail", "thumbnails", "image", "images", "render", "rendering", "screenshot"},
	"fix":    {"broken", "bug", "bugs", "error", "errors", "crash", "crashes", "fail", "fails", "failing", "fix", "wrong", "bozuk", "hata", "calismiyor", "issue"},
	"deploy": {"deploy", "deployed", "live", "publish", "release", "ship", "push", "domain", "dns", "yayinla"},
	"write":  {"blog", "post", "essay", "article", "write", "rewrite", "copy", "draft", "readme", "docs"},
	"review": {"review", "verify", "test", "tests", "check", "quality", "accept", "acceptance"},
}

// frontendStack marks a project whose work is visual.
var frontendStack = map[string]bool{"next": true, "react": true, "vue": true, "svelte": true, "astro": true, "html": true, "css": true, "tailwind": true, "vite": true, "jekyll": true, "hugo": true, "node": false}

// Assemble builds the context for one turn.
func (a *Assembler) Assemble(ctx context.Context, t Turn) Assembly {
	start := time.Now()
	words := wordsOf(t.Message)
	out := Assembly{Refs: a.refs(t, words)}
	resolved := map[string]bool{}
	for _, r := range out.Refs {
		if r.Confident() {
			resolved[r.Candidates[0].Entity] = true
		}
	}
	out.Task = a.taskOf(words, resolved)
	out.Standards = a.standards(words, out.Task, resolved)
	out.Recent = a.recent(ctx, out.Refs)
	out.Block = a.render(out)
	out.Took = time.Since(start)
	return out
}

// taskOf names the task classes of a message, sorted: its words, and for a
// fix the stack of the projects it is about.
func (a *Assembler) taskOf(words []string, resolved map[string]bool) []string {
	class := map[string]bool{}
	for c, known := range taskClasses {
		for _, w := range words {
			if slices.Contains(known, w) {
				class[c] = true
			}
		}
	}
	if class["fix"] {
		for e := range resolved {
			if p := a.World.Project(e); p != nil && slices.ContainsFunc(p.Stack, func(s string) bool { return frontendStack[strings.ToLower(s)] }) {
				class["ui"] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(class))
}

// maxStandards is how many standards one block carries.
const maxStandards = 4

// standards are the active how-to-work records that apply to this kind of
// task or are about what was resolved, best first. Nothing when there is no
// task.
func (a *Assembler) standards(words, task []string, resolved map[string]bool) []*MemoryRecord {
	if a.Mem == nil || len(task) == 0 && len(resolved) == 0 {
		return nil
	}
	terms := map[string]bool{}
	for _, c := range task {
		terms[stem(c)] = true
		for _, w := range taskClasses[c] {
			terms[stem(w)] = true
		}
	}
	for _, w := range words {
		if !stopwords[w] && len(w) > 2 {
			terms[stem(w)] = true
		}
	}
	type scored struct {
		r *MemoryRecord
		s float64
	}
	var std []scored
	for _, r := range a.Mem.Records() {
		if s := standardScore(r, terms, resolved); s >= 2 {
			std = append(std, scored{&r, s})
		}
	}
	sort.SliceStable(std, func(i, j int) bool { return std[i].s > std[j].s })
	var out []*MemoryRecord
	for _, x := range std[:min(maxStandards, len(std))] {
		out = append(out, x.r)
	}
	return out
}

// standardScore rates how well r applies; 0 when it does not.
func standardScore(r MemoryRecord, terms, resolved map[string]bool) float64 {
	if r.Status != "active" || strings.HasPrefix(r.Scope, "task:") || r.Kind == "verdict" || r.Kind == "name" {
		return 0
	}
	about := slices.ContainsFunc(r.About, func(e string) bool { return resolved[e] })
	if strings.HasPrefix(r.Scope, "project:") && !resolved[r.Scope] && !about {
		return 0
	}
	s := 2*termHits(terms, r.AppliesWhen) + termHits(terms, r.Key+" "+r.Text)
	if about {
		s += 3
	}
	if r.Source == "user" {
		s += 0.5
	}
	return s
}

// recent is what happened lately on each confidently resolved entity.
func (a *Assembler) recent(ctx context.Context, refs []Ref) []string {
	var out []string
	for _, r := range refs {
		if !r.Confident() {
			continue
		}
		e := r.Candidates[0].Entity
		id := strings.TrimPrefix(e, "project:")
		for _, ep := range a.World.EpisodesFor(e, 2) {
			line := fmt.Sprintf("%s %s: %q (%d turns", id, ep.Ended.Format("01-02"), clip(cmp.Or(ep.Title, ep.First), 70), ep.Turns)
			if len(ep.Edited) > 0 {
				line += ", edited " + firstOf(ep.Edited, 3)
			}
			out = append(out, line+")")
		}
		if p := a.World.Project(e); a.Git && p != nil {
			if dirty := gitDirty(ctx, p.Path); len(dirty) > 0 {
				out = append(out, id+" uncommitted: "+firstOf(dirty, 4))
			}
		}
	}
	return out
}

// firstOf joins the first n names and counts the rest.
func firstOf(names []string, n int) string {
	if len(names) <= n {
		return strings.Join(names, ", ")
	}
	return strings.Join(names[:n], ", ") + fmt.Sprintf(" +%d", len(names)-n)
}

// render writes the block, cut to the budget: refs first, then standards,
// then recent.
func (a *Assembler) render(x Assembly) string {
	if len(x.Refs) == 0 && len(x.Standards) == 0 {
		return ""
	}
	budget := a.Budget
	if budget == 0 {
		budget = 1500
	}
	limit := budget * 4
	var b strings.Builder
	b.WriteString("<context>\n")
	put := func(s string) bool {
		if b.Len()+len(s)+len("</context>") > limit {
			return false
		}
		b.WriteString(s)
		return true
	}
	if len(x.Refs) > 0 {
		put("refs:\n")
		for _, r := range x.Refs {
			var alts []string
			for i, c := range r.Candidates {
				if i == 3 || (i > 0 && c.Share < 0.15) {
					break
				}
				s := fmt.Sprintf("%s %.2f", strings.TrimPrefix(c.Entity, "project:"), c.Share)
				if i == 0 {
					if p := a.World.Project(c.Entity); p != nil {
						s = fmt.Sprintf("%s (%s) %.2f", strings.TrimPrefix(c.Entity, "project:"), p.Path, c.Share)
					}
					s += " · " + c.By
					if len(c.Copies) > 0 {
						s += " · other checkouts: " + strings.Join(trimIDs(c.Copies), ", ")
					}
				}
				alts = append(alts, s)
			}
			line := fmt.Sprintf("  %q → %s", r.Mention, strings.Join(alts, " | "))
			if !r.Confident() {
				line += "  (ambiguous)"
			}
			put(line + "\n")
		}
	}
	if len(x.Standards) > 0 {
		head := "standards"
		if len(x.Task) > 0 {
			head += " (" + strings.Join(x.Task, ", ") + ")"
		}
		put(head + ":\n")
		for _, r := range x.Standards {
			src := r.Source
			if n := len(r.Episodes); n > 1 {
				src += fmt.Sprintf(", %d episodes", n)
			}
			if !put(fmt.Sprintf("  %s: %s (%s, %s)\n", r.Key, oneLine(r.Text, 220), src, r.ID)) {
				break
			}
		}
	}
	if len(x.Recent) > 0 {
		put("recent:\n")
		for _, l := range x.Recent {
			if !put("  " + l + "\n") {
				break
			}
		}
	}
	b.WriteString("</context>")
	return b.String()
}

func trimIDs(ids []string) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = strings.TrimPrefix(id, "project:")
	}
	return out
}

// gitDirty lists the changed files of the repo at dir.
func gitDirty(ctx context.Context, dir string) []string {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, "git", "-c", "core.fsmonitor=false", "-C", dir, "status", "--porcelain", "-uno").Output()
	if err != nil {
		return nil
	}
	var out []string
	for _, l := range strings.Split(strings.TrimRight(string(b), "\r\n"), "\n") {
		if len(l) > 3 {
			out = append(out, strings.TrimSpace(l[3:]))
		}
	}
	return out
}
