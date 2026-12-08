package axon

// Context assembly: the read path of ORCHESTRATOR.md rule 2. Before the model
// sees a message, code resolves what it refers to (projects, by name, URL,
// path, the user's own names in memory, or the conversation's focus), loads
// the user's standards for that kind of task, and the recent episodes on what
// was resolved. No model call. A message that resolves to nothing loads
// nothing (rule 5, proportion).

import (
	"context"
	"fmt"
	"math"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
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

// form is one way a thing is known, normalized for matching.
type form struct {
	entity, text, compact, by string
	user                      bool // a name the user gave it (memory)
	weight                    float64
}

// nameWeight is how much a kind of name counts: a folder or project id is
// what people say; a README title is a description.
var nameWeight = map[string]float64{"id": 1, "dir": 1, "remote": 0.9, "package": 0.85, "module": 0.85, "domain": 1, "readme": 0.7}

func (a *Assembler) worldForms() []form {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.of == a.World && a.forms != nil {
		return a.forms
	}
	var forms []form
	for _, p := range a.World.Projects {
		seen := map[string]bool{}
		for _, n := range append([]Name{{Form: strings.TrimPrefix(p.ID, "project:"), Source: "id"}}, p.Names...) {
			f := strings.Join(tokens(n.Form), " ")
			if f == "" || seen[f] {
				continue
			}
			seen[f] = true
			w := 0.0
			for _, src := range strings.Split(n.Source, ",") {
				w = math.Max(w, nameWeight[strings.TrimSpace(src)])
			}
			if w == 0 {
				w = 0.7
			}
			forms = append(forms, form{entity: p.ID, text: f, compact: strings.ReplaceAll(f, " ", ""), by: "name " + n.Form + " (" + n.Source + ")", weight: w})
		}
	}
	a.forms, a.of = forms, a.World
	return forms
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

var (
	urlRe    = regexp.MustCompile(`(?i)(?:https?://)?((?:[a-z0-9-]+\.)+[a-z]{2,})(/[^\s)"'>]*)?`)
	pathRe   = regexp.MustCompile(`(?i)[a-z]:[\\/][^\s"'<>|*?]+`)
	pronouns = map[string]bool{"it": true, "its": true, "that": true, "this": true, "there": true, "bunu": true, "onu": true, "orada": true, "sunu": true, "burada": true, "oraya": true}
	// "the app", "the game": a definite description falls back to focus.
	definites  = map[string]bool{"app": true, "game": true, "site": true, "website": true, "project": true, "repo": true, "page": true, "server": true, "oyun": true, "oyunu": true, "uygulama": true, "proje": true}
	possessive = map[string]bool{"my": true, "our": true, "benim": true, "bizim": true}
)

// stopwords are words too common to name anything on their own: no prefix or
// typo matching, and an exact match is weak.
var stopwords = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`a an the it its is are was be been to of in on at for with by from as and or not no yes
		i me my we our us you your he she they them this that these those there here what which who how why when where
		do does did done make made get got go going see run open check fix fixed find show tell give put take let
		can could would should will just now also still very really more most some any all every one two new old
		up down out off over again then than too so but if else about into like want need know think say said use
		app apps site web website page pages home main game games lab labs blog test tests data log logs api server
		code repo repos project projects file files doc docs chat video ai ml model models cloud cache mail email
		user users task tasks work works job jobs time way ways thing things stuff hey hi ok okay please thanks sure
		bu su o bir ve ile de da ne ya lan dostum abi icin gibi var yok mi mu daha cok cok sey seyi simdi hemen`) {
		m[w] = true
	}
	return m
}()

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
	now := time.Now()
	if a.Now != nil {
		now = a.Now()
	}
	var out Assembly
	msg := t.Message
	toks := tokens(msg)

	// 1-2. mentions → scored candidates, per mention
	type hit struct {
		score float64
		by    string
	}
	byMention := map[string]map[string]hit{} // mention → entity → best hit
	add := func(mention, entity, by string, s float64) {
		if byMention[mention] == nil {
			byMention[mention] = map[string]hit{}
		}
		if h, ok := byMention[mention][entity]; !ok || s > h.score {
			byMention[mention][entity] = hit{s, by}
		}
	}

	// URLs and domains: exact evidence.
	for _, m := range urlRe.FindAllStringSubmatch(msg, -1) {
		host := strings.TrimPrefix(strings.ToLower(m[1]), "www.")
		if !strings.Contains(host, ".") || strings.HasSuffix(host, ".md") || strings.HasSuffix(host, ".go") || strings.HasSuffix(host, ".json") {
			continue
		}
		full := host + strings.ToLower(m[2])
		for _, p := range a.World.Projects {
			for _, d := range p.Domains {
				if strings.TrimPrefix(strings.ToLower(d), "www.") == host {
					add(m[0], p.ID, "domain "+host, 1)
				}
			}
			if p.Remote != "" && strings.HasPrefix(full+"/", strings.ToLower(p.Remote)+"/") {
				add(m[0], p.ID, "repo "+p.Remote, 1)
			}
		}
	}
	// Paths.
	for _, m := range pathRe.FindAllString(msg, -1) {
		mp := normPath(m)
		for _, p := range a.World.Projects {
			pp := normPath(p.Path)
			if mp == pp || strings.HasPrefix(mp, pp+"/") {
				add(m, p.ID, "path", 1)
			}
		}
	}

	// Names: n-grams of the rest of the message (URLs, paths and file names
	// are evidence above, not words) against every form a thing is known by.
	toks = tokens(pathRe.ReplaceAllString(urlRe.ReplaceAllString(msg, " · "), " · "))
	forms := append([]form(nil), a.worldForms()...)
	if a.Mem != nil {
		for f, hits := range a.Mem.Names() {
			nf := strings.Join(tokens(f), " ")
			for _, h := range hits {
				w := 0.9
				if h.User {
					w = 1
				}
				forms = append(forms, form{entity: h.Entity, text: nf, compact: strings.ReplaceAll(nf, " ", ""), by: "you call it " + f + " (" + h.RecordID + ")", user: true, weight: w})
			}
		}
	}
	grams := ngrams(toks, 4)
	for _, g := range grams {
		gc := strings.ReplaceAll(g, " ", "")
		allStop := true
		ws := strings.Fields(g)
		for _, w := range ws {
			if !stopwords[w] {
				allStop = false
			}
		}
		// "cortex is", "the lab": a gram starting or ending in a stopword
		// counts only as a whole name, never as a prefix or a typo
		edgeStop := len(ws) > 1 && (stopwords[ws[0]] || stopwords[ws[len(ws)-1]])
		for _, f := range forms {
			s := 0.0
			switch {
			case g == f.text || gc == f.compact:
				s = 1
				if allStop && !f.user {
					s = 0.3 // "notify", "lab": a common word that happens to be a name
				}
			case allStop || edgeStop || len(gc) < 3:
			case strings.HasPrefix(f.text, g) && (len(f.text) == len(g) || f.text[len(g)] == ' ' || len(gc) >= 4):
				s = 0.55 + 0.35*float64(len(gc))/float64(len(f.compact))
			case len(gc) < 5 || gc[0] != f.compact[0]: // typos rarely hit the first letter
			case editDistance(gc, f.compact, 2) <= 1:
				s = 0.8
			case len(gc) >= 8 && editDistance(gc, f.compact, 2) <= 2:
				s = 0.6
			}
			if s > 0 {
				add(g, f.entity, f.by, s*f.weight)
			}
		}
	}
	// "my website": what a project is, derived (it serves a domain).
	for i, w := range toks {
		if (w == "website" || w == "site" || w == "sitem" || w == "sitemi") && (i > 0 && possessive[toks[i-1]] || strings.HasPrefix(w, "sitem")) {
			mention := w
			if i > 0 && possessive[toks[i-1]] {
				mention = toks[i-1] + " " + w
			}
			for _, p := range a.World.Projects {
				if len(p.Domains) > 0 {
					add(mention, p.ID, "serves "+p.Domains[0], 0.5)
				}
			}
		}
	}

	// Longest mentions first; a mention inside an accepted one ("k8s" in "k8s
	// platform lab") is consumed by it. Then sharpen per mention.
	mentions := make([]string, 0, len(byMention))
	for m := range byMention {
		mentions = append(mentions, m)
	}
	sort.Slice(mentions, func(i, j int) bool {
		if len(mentions[i]) != len(mentions[j]) {
			return len(mentions[i]) > len(mentions[j])
		}
		return mentions[i] < mentions[j]
	})
	taken := map[string]float64{} // entity → best score already shown
	var accepted []string
	for _, m := range mentions {
		inside := false
		for _, acc := range accepted {
			if strings.Contains(" "+acc+" ", " "+m+" ") {
				inside = true
			}
		}
		if inside {
			continue
		}
		var cands []Candidate
		for e, h := range byMention[m] {
			if s, ok := taken[e]; ok && s >= h.score {
				continue
			}
			p := a.World.Project(e)
			rec := 0.5
			if p != nil {
				last := p.Active
				if p.LastSession.After(last) {
					last = p.LastSession
				}
				if !last.IsZero() {
					rec = math.Pow(0.5, now.Sub(last).Hours()/24/30)
				}
			}
			s := h.score * (0.8 + 0.2*rec)
			if hasString(t.Focus, e) {
				s = math.Min(1, s+0.1)
			}
			cands = append(cands, Candidate{Entity: e, Score: s, By: h.by})
		}
		cands = groupCopies(a.World, cands)
		if len(cands) == 0 || cands[0].Score < 0.45 {
			continue
		}
		for _, c := range cands {
			taken[c.Entity] = math.Max(taken[c.Entity], c.Score)
		}
		accepted = append(accepted, m)
		out.Refs = append(out.Refs, Ref{Mention: m, Candidates: cands})
	}
	out.Refs = dedupeRefs(out.Refs)

	// Pronouns and definite descriptions fall back to the focus.
	if len(out.Refs) == 0 && len(t.Focus) > 0 {
		for i, w := range toks {
			if pronouns[w] || definites[w] && i > 0 && (toks[i-1] == "the" || toks[i-1] == "this" || toks[i-1] == "that") {
				out.Refs = append(out.Refs, Ref{Mention: w, Candidates: []Candidate{{Entity: t.Focus[0], Score: 0.7, Share: 1, By: "focus"}}})
				break
			}
		}
	}

	// 4. task classes: the message's words and the resolved projects' stack.
	class := map[string]bool{}
	for _, w := range toks {
		for c, ws := range taskClasses {
			for _, x := range ws {
				if w == x {
					class[c] = true
				}
			}
		}
	}
	resolved := map[string]bool{}
	for _, r := range out.Refs {
		if r.Confident() {
			resolved[r.Candidates[0].Entity] = true
			if p := a.World.Project(r.Candidates[0].Entity); p != nil && class["fix"] {
				for _, s := range p.Stack {
					if frontendStack[strings.ToLower(s)] {
						class["ui"] = true
					}
				}
			}
		}
	}
	for c := range class {
		out.Task = append(out.Task, c)
	}
	sort.Strings(out.Task)

	// Standards: active how-to-work records that apply to this kind of task or
	// are about what was resolved. Nothing when there is no task.
	if a.Mem != nil && (len(class) > 0 || len(resolved) > 0) {
		terms := map[string]bool{}
		for c := range class {
			terms[stem(c)] = true
			for _, w := range taskClasses[c] {
				terms[stem(w)] = true
			}
		}
		for _, w := range toks {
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
			if r.Status != "active" || strings.HasPrefix(r.Scope, "task:") || r.Kind == "verdict" || r.Kind == "name" {
				continue
			}
			r := r
			about := false
			for _, e := range r.About {
				if resolved[e] {
					about = true
				}
			}
			if strings.HasPrefix(r.Scope, "project:") && !resolved[r.Scope] && !about {
				continue
			}
			s := 2*termHits(terms, r.AppliesWhen) + termHits(terms, r.Key+" "+r.Text)
			if about {
				s += 3
			}
			if r.Source == "user" {
				s += 0.5
			}
			if s >= 2 {
				std = append(std, scored{&r, s})
			}
		}
		sort.SliceStable(std, func(i, j int) bool { return std[i].s > std[j].s })
		for i, x := range std {
			if i == 4 {
				break
			}
			out.Standards = append(out.Standards, x.r)
		}
	}

	// 3. recent: what happened lately on each confidently resolved entity.
	for _, r := range out.Refs {
		if !r.Confident() {
			continue
		}
		e := r.Candidates[0].Entity
		for _, ep := range a.World.EpisodesFor(e, 2) {
			what := ep.Title
			if what == "" {
				what = ep.First
			}
			line := fmt.Sprintf("%s %s: %q (%d turns", strings.TrimPrefix(e, "project:"), ep.Ended.Format("01-02"), clip(what, 70), ep.Turns)
			if len(ep.Edited) > 0 {
				shown := ep.Edited
				if len(shown) > 3 {
					shown = shown[:3]
				}
				line += ", edited " + strings.Join(shown, ", ")
				if len(ep.Edited) > 3 {
					line += fmt.Sprintf(" +%d", len(ep.Edited)-3)
				}
			}
			out.Recent = append(out.Recent, line+")")
		}
		if a.Git {
			if p := a.World.Project(e); p != nil {
				if dirty := gitDirty(ctx, p.Path); len(dirty) > 0 {
					line := fmt.Sprintf("%s uncommitted: %s", strings.TrimPrefix(e, "project:"), strings.Join(dirty[:min(4, len(dirty))], ", "))
					if len(dirty) > 4 {
						line += fmt.Sprintf(" +%d", len(dirty)-4)
					}
					out.Recent = append(out.Recent, line)
				}
			}
		}
	}

	out.Block = a.render(out)
	out.Took = time.Since(start)
	return out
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

// groupCopies folds checkouts of the same repo into one candidate (the
// likeliest one) and sharpens the scores into shares.
func groupCopies(w *World, cs []Candidate) []Candidate {
	sort.SliceStable(cs, func(i, j int) bool {
		if cs[i].Score != cs[j].Score {
			return cs[i].Score > cs[j].Score
		}
		return cs[i].Entity < cs[j].Entity
	})
	var out []Candidate
	group := map[string]int{}
	for _, c := range cs {
		key := c.Entity
		if p := w.Project(c.Entity); p != nil && p.Remote != "" {
			key = p.Remote
		}
		if i, ok := group[key]; ok {
			out[i].Copies = append(out[i].Copies, c.Entity)
			continue
		}
		group[key] = len(out)
		out = append(out, c)
	}
	sum := 0.0
	for _, c := range out {
		sum += math.Pow(c.Score, 8)
	}
	for i := range out {
		out[i].Share = math.Pow(out[i].Score, 8) / sum
	}
	return out
}

func dedupeRefs(rs []Ref) []Ref {
	best := map[string]int{}
	var out []Ref
	for _, r := range rs {
		e := r.Candidates[0].Entity
		if i, ok := best[e]; ok {
			if r.Candidates[0].Score > out[i].Candidates[0].Score {
				out[i] = r
			}
			continue
		}
		best[e] = len(out)
		out = append(out, r)
	}
	// An unsure mention that a sure one explains ("my website" next to
	// "atakangul.com") is the same thing said twice.
	sure := map[string]bool{}
	for _, r := range out {
		if r.Confident() {
			sure[r.Candidates[0].Entity] = true
			for _, c := range r.Candidates[0].Copies {
				sure[c] = true
			}
		}
	}
	kept := out[:0]
	for _, r := range out {
		explained := false
		if !r.Confident() {
			for _, c := range r.Candidates {
				explained = explained || sure[c.Entity]
				for _, cp := range c.Copies {
					explained = explained || sure[cp]
				}
			}
		}
		if !explained {
			kept = append(kept, r)
		}
	}
	out = kept
	sort.SliceStable(out, func(i, j int) bool { return out[i].Candidates[0].Score > out[j].Candidates[0].Score })
	return out
}

// tokens lower-cases, folds Turkish letters and splits on anything that is
// not a letter or digit.
func tokens(s string) []string {
	s = strings.NewReplacer("İ", "i", "I", "i", "ı", "i", "ş", "s", "Ş", "s", "ğ", "g", "Ğ", "g", "ç", "c", "Ç", "c", "ö", "o", "Ö", "o", "ü", "u", "Ü", "u").Replace(s)
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

func ngrams(toks []string, n int) []string {
	var out []string
	seen := map[string]bool{}
	for i := range toks {
		for k := 1; k <= n && i+k <= len(toks); k++ {
			g := strings.Join(toks[i:i+k], " ")
			if !seen[g] {
				seen[g] = true
				out = append(out, g)
			}
		}
	}
	return out
}

// editDistance is optimal-string-alignment distance (Levenshtein plus
// adjacent transpositions), giving up (returning max+1) once it
// is past max.
func editDistance(a, b string, max int) int {
	if d := len(a) - len(b); d > max || -d > max {
		return max + 1
	}
	var buf [3 * 64]int
	n := len(b) + 1
	if 3*n > len(buf) {
		return max + 1
	}
	pp, prev, cur := buf[:n], buf[n:2*n], buf[2*n:3*n]
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		low := cur[0]
		for j := 1; j <= len(b); j++ {
			c := 1
			if a[i-1] == b[j-1] {
				c = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+c)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				cur[j] = min(cur[j], pp[j-2]+1) // transposition
			}
			low = min(low, cur[j])
		}
		if low > max {
			return max + 1
		}
		pp, prev, cur = prev, cur, pp
	}
	return prev[len(b)]
}

func stem(w string) string {
	if len(w) > 5 {
		return w[:5]
	}
	return w
}

func termHits(terms map[string]bool, s string) float64 {
	n := 0.0
	seen := map[string]bool{}
	for _, w := range tokens(s) {
		st := stem(w)
		if len(w) > 2 && !stopwords[w] && terms[st] && !seen[st] {
			seen[st] = true
			n++
		}
	}
	return n
}

func normPath(p string) string {
	return strings.TrimRight(strings.ToLower(strings.ReplaceAll(p, `\`, "/")), "/.,;:")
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
	b, err := exec.CommandContext(ctx, "git", "-C", dir, "status", "--porcelain", "-uno").Output()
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
