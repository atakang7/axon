package axon

// Mentions: what a message refers to. Every URL, path and name in it is
// matched against the world index and the user's own names, and the matches
// are scored into Refs.

import (
	"cmp"
	"maps"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
)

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

// wordsOf is a message's words without its URLs, paths and file names, which
// are evidence of their own and not words.
func wordsOf(msg string) []string {
	return tokens(pathRe.ReplaceAllString(urlRe.ReplaceAllString(msg, " · "), " · "))
}

// refs resolves the mentions of a message, best first. A message that names
// nothing falls back to the focus for "it" and "the app".
func (a *Assembler) refs(t Turn, words []string) []Ref {
	ms := mentions{}
	a.matchURLs(ms, t.Message)
	a.matchPaths(ms, t.Message)
	a.matchNames(ms, words)
	a.matchMySite(ms, words)
	refs := dedupeRefs(a.rank(ms, t.Focus))
	if len(refs) > 0 || len(t.Focus) == 0 {
		return refs
	}
	for i, w := range words {
		definite := definites[w] && i > 0 && (words[i-1] == "the" || words[i-1] == "this" || words[i-1] == "that")
		if pronouns[w] || definite {
			return []Ref{{Mention: w, Candidates: []Candidate{{Entity: t.Focus[0], Score: 0.7, Share: 1, By: "focus"}}}}
		}
	}
	return nil
}

// hit is how well a mention matched an entity, and by what.
type hit struct {
	score float64
	by    string
}

// mentions is the best hit per mention and entity.
type mentions map[string]map[string]hit

func (ms mentions) add(mention, entity, by string, score float64) {
	if ms[mention] == nil {
		ms[mention] = map[string]hit{}
	}
	if h, ok := ms[mention][entity]; !ok || score > h.score {
		ms[mention][entity] = hit{score, by}
	}
}

// matchURLs finds the projects a URL or domain belongs to: exact evidence.
func (a *Assembler) matchURLs(ms mentions, msg string) {
	for _, m := range urlRe.FindAllStringSubmatch(msg, -1) {
		host := strings.TrimPrefix(strings.ToLower(m[1]), "www.")
		if strings.HasSuffix(host, ".md") || strings.HasSuffix(host, ".go") || strings.HasSuffix(host, ".json") {
			continue // a file name
		}
		full := host + strings.ToLower(m[2])
		for _, p := range a.World.Projects {
			for _, d := range p.Domains {
				if strings.TrimPrefix(strings.ToLower(d), "www.") == host {
					ms.add(m[0], p.ID, "domain "+host, 1)
				}
			}
			if p.Remote != "" && strings.HasPrefix(full+"/", strings.ToLower(p.Remote)+"/") {
				ms.add(m[0], p.ID, "repo "+p.Remote, 1)
			}
		}
	}
}

func (a *Assembler) matchPaths(ms mentions, msg string) {
	for _, m := range pathRe.FindAllString(msg, -1) {
		mp := normPath(m)
		for _, p := range a.World.Projects {
			pp := normPath(p.Path)
			if mp == pp || strings.HasPrefix(mp, pp+"/") {
				ms.add(m, p.ID, "path", 1)
			}
		}
	}
}

// matchNames tries the message's n-grams against every form a thing is
// known by.
func (a *Assembler) matchNames(ms mentions, words []string) {
	forms := append(slices.Clone(a.worldForms()), a.userForms()...)
	for _, text := range ngrams(words, 4) {
		g := newGram(text)
		for _, f := range forms {
			if s := g.match(f); s > 0 {
				ms.add(text, f.entity, f.by, s*f.weight)
			}
		}
	}
}

// userForms are the names memory has for things.
func (a *Assembler) userForms() []form {
	if a.Mem == nil {
		return nil
	}
	var forms []form
	for name, hits := range a.Mem.Names() {
		text := strings.Join(tokens(name), " ")
		for _, h := range hits {
			w := 0.9
			if h.User {
				w = 1
			}
			forms = append(forms, form{entity: h.Entity, text: text, compact: strings.ReplaceAll(text, " ", ""), by: "you call it " + name + " (" + h.RecordID + ")", user: true, weight: w})
		}
	}
	return forms
}

// gram is a run of the message's words, prepared for matching.
type gram struct {
	text, compact string
	// common: only stopwords. edge: it starts or ends in one ("axon is",
	// "the lab"), so it counts only as a whole name, never as a prefix or a
	// typo.
	common, edge bool
}

func newGram(text string) gram {
	words := strings.Fields(text)
	return gram{
		text:    text,
		compact: strings.ReplaceAll(text, " ", ""),
		common:  !slices.ContainsFunc(words, func(w string) bool { return !stopwords[w] }),
		edge:    len(words) > 1 && (stopwords[words[0]] || stopwords[words[len(words)-1]]),
	}
}

// match scores the gram as a way of saying f, 0 to 1.
func (g gram) match(f form) float64 {
	switch {
	case g.text == f.text || g.compact == f.compact:
		if g.common && !f.user {
			return 0.3 // "notify", "lab": a common word that happens to be a name
		}
		return 1
	case g.common || g.edge || len(g.compact) < 3:
		return 0
	case strings.HasPrefix(f.text, g.text) && (f.text[len(g.text)] == ' ' || len(g.compact) >= 4):
		return 0.55 + 0.35*float64(len(g.compact))/float64(len(f.compact))
	case len(g.compact) < 5 || g.compact[0] != f.compact[0]: // typos rarely hit the first letter
		return 0
	}
	switch d := editDistance(g.compact, f.compact, 2); {
	case d <= 1:
		return 0.8
	case d == 2 && len(g.compact) >= 8:
		return 0.6
	}
	return 0
}

// matchMySite reads "my website" as what a project is: it serves a domain.
func (a *Assembler) matchMySite(ms mentions, words []string) {
	for i, w := range words {
		owned := i > 0 && possessive[words[i-1]]
		turkish := w == "sitem" || w == "sitemi" // the possessive is in the word
		if !turkish && !(owned && (w == "website" || w == "site")) {
			continue
		}
		mention := w
		if owned {
			mention = words[i-1] + " " + w
		}
		for _, p := range a.World.Projects {
			if len(p.Domains) > 0 {
				ms.add(mention, p.ID, "serves "+p.Domains[0], 0.5)
			}
		}
	}
}

// rank turns hits into refs, longest mention first; a mention inside an
// accepted one ("k8s" in "k8s platform lab") is consumed by it.
func (a *Assembler) rank(ms mentions, focus []string) []Ref {
	order := slices.SortedFunc(maps.Keys(ms), func(x, y string) int {
		return cmp.Or(cmp.Compare(len(y), len(x)), cmp.Compare(x, y))
	})
	now := time.Now()
	if a.Now != nil {
		now = a.Now()
	}
	taken := map[string]float64{} // entity → best score already shown
	var refs []Ref
	for _, m := range order {
		if slices.ContainsFunc(refs, func(r Ref) bool { return strings.Contains(" "+r.Mention+" ", " "+m+" ") }) {
			continue
		}
		var cands []Candidate
		for e, h := range ms[m] {
			if s, ok := taken[e]; ok && s >= h.score {
				continue
			}
			s := h.score * (0.8 + 0.2*recency(a.World.Project(e), now))
			if hasString(focus, e) {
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
		refs = append(refs, Ref{Mention: m, Candidates: cands})
	}
	return refs
}

// recency halves every 30 days since p was last worked on; 0.5 when unknown.
func recency(p *Project, now time.Time) float64 {
	if p == nil {
		return 0.5
	}
	last := p.Active
	if p.LastSession.After(last) {
		last = p.LastSession
	}
	if last.IsZero() {
		return 0.5
	}
	return math.Pow(0.5, now.Sub(last).Hours()/24/30)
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
