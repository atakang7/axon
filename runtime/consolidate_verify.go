package axon

import (
	"context"
	"fmt"
	"os"
	"strings"
)

// verify checks an op by code and builds its record. A non-empty reason
// rejects it.
func (c *Consolidator) verify(op Op, t Transcript) (MemoryRecord, string) {
	switch op.Op {
	case "noop":
		return MemoryRecord{}, "noop"
	case "add", "update", "supersede":
	default:
		return MemoryRecord{}, "unknown op"
	}
	if r := c.recordByID(op.ID); op.Kind == "" && r != nil {
		op.Kind = r.Kind
	}
	if !opKinds[op.Kind] {
		return MemoryRecord{}, "kind " + op.Kind
	}
	if op.Op != "add" {
		r := c.recordByID(op.ID)
		if r == nil || !live(*r) {
			return MemoryRecord{}, "no live record " + op.ID
		}
	}
	msg, ok := findQuote(t.Msgs, op.Msg, op.Quote)
	if !ok {
		return MemoryRecord{}, "quote not in a user message"
	}
	if quotesInjected(op.Quote) || quotesInjected(op.Text) {
		return MemoryRecord{}, "injected"
	}
	var about []string
	for _, a := range op.About {
		a = strings.TrimSpace(a)
		if c.World != nil && a != "user" && !strings.HasPrefix(a, "project:") && c.World.Project("project:"+a) != nil {
			a = "project:" + a
		}
		if a == "user" || c.World == nil && strings.HasPrefix(a, "project:") || c.World != nil && c.World.Project(a) != nil {
			about = append(about, a)
		}
	}
	if len(about) == 0 && len(op.About) == 0 {
		about = []string{"user"}
	}
	if len(about) == 0 {
		return MemoryRecord{}, "unknown entity " + strings.Join(op.About, ",")
	}
	if (op.Kind == "verdict" || op.Kind == "name" || op.Kind == "decision") && !strings.HasPrefix(about[0], "project:") {
		return MemoryRecord{}, op.Kind + " needs a project"
	}
	if op.Kind == "name" && !formsSaid(op.Forms, t.Msgs) {
		return MemoryRecord{}, "name form never said"
	}
	if op.Kind != "name" && (len(strings.Fields(op.Text)) < 3 || len(strings.Fields(op.Text)) > 40) {
		return MemoryRecord{}, "text length"
	}
	src := "consolidator"
	if op.Stated {
		src = "user"
	}
	return MemoryRecord{
		Kind: op.Kind, Key: op.Key, Text: op.Text, About: about, Forms: op.Forms,
		AppliesWhen: op.AppliesWhen, Quote: op.Quote, Source: src,
		Evidence: fmt.Sprintf("%s#%d", t.Session, msg), Episodes: []string{t.Session},
	}, ""
}

// resolveTarget repairs the target of an update or supersede: the model
// sometimes cites a record by its key, or leaves the id out. A key that names
// exactly one live record is taken as that record; an op with no target left
// becomes an add (rule when it gave no kind).
func (c *Consolidator) resolveTarget(op Op) Op {
	if op.Op != "update" && op.Op != "supersede" {
		return op
	}
	if r := c.recordByID(op.ID); r != nil && live(*r) {
		return op
	}
	for _, k := range []string{op.ID, op.Key} {
		if k == "" {
			continue
		}
		var hit []string
		c.Mem.mu.Lock()
		for id, r := range c.Mem.recs {
			if live(*r) && r.Key == k {
				hit = append(hit, id)
			}
		}
		c.Mem.mu.Unlock()
		if len(hit) == 1 {
			op.ID = hit[0]
			return op
		}
	}
	if op.ID == "" {
		op.Op = "add"
		if op.Kind == "" {
			op.Kind = "rule"
		}
	}
	return op
}

func (c *Consolidator) recordByID(id string) *MemoryRecord {
	c.Mem.mu.Lock()
	defer c.Mem.mu.Unlock()
	if r := c.Mem.recs[id]; r != nil {
		cp := *r
		return &cp
	}
	return nil
}

// findQuote finds the user message holding quote: the cited one first, then
// any. Words are compared folded, so case and punctuation do not matter.
func findQuote(ms []TranscriptMsg, cited int, quote string) (int, bool) {
	q := strings.Join(tokens(quote), " ")
	if len(strings.Fields(q)) == 0 {
		return 0, false
	}
	in := func(i int) bool {
		return i >= 0 && i < len(ms) && ms[i].Role == "user" &&
			strings.Contains(" "+strings.Join(tokens(ms[i].Text), " ")+" ", " "+q+" ")
	}
	if in(cited) {
		return cited, true
	}
	for i := range ms {
		if in(i) {
			return i, true
		}
	}
	return 0, false
}

func formsSaid(forms []string, ms []TranscriptMsg) bool {
	if len(forms) == 0 {
		return false
	}
	for _, f := range forms {
		if _, ok := findQuote(ms, -1, f); !ok {
			return false
		}
	}
	return true
}

// paraphrase finds a live record that says what op says, by words: the same
// kind family and scope, and most content words shared. The model is asked
// to update such a record; this catches the times it adds one anyway.
func (c *Consolidator) paraphrase(ctx context.Context, op Op, t Transcript) string {
	family := func(k string) string {
		if k == "rule" || k == "taste" || k == "lesson" {
			return "advice"
		}
		return k
	}
	var vec []float32
	if c.Mem.embed != nil {
		vec, _ = c.Mem.embed.One(ctx, op.Text)
	}
	best, bestSim := "", 0.0
	for _, r := range c.related(t) {
		if family(r.Kind) != family(op.Kind) {
			continue
		}
		// meaning when both sides have vectors (scaled so the cutoffs meet),
		// shared words otherwise
		sim := similarity(op.Text+" "+op.Key, r.Text+" "+r.Key)
		if len(vec) > 0 && len(r.Vector) > 0 {
			sim = max(sim, cosine(vec, r.Vector)*0.6/paraphraseCos)
		}
		if os.Getenv("AXON_CONSOLIDATE_DEBUG") != "" && sim > 0.3 {
			fmt.Fprintf(os.Stderr, "paraphrase %.2f %q ~ %q\n", sim*paraphraseCos/0.6, clip(op.Text, 60), clip(r.Text, 60))
		}
		if sim > bestSim {
			best, bestSim = r.ID, sim
		}
	}
	if bestSim >= 0.6 {
		return best
	}
	return ""
}

// unrelated reports an update or supersede whose target shares almost no
// content with it: the model picked the wrong record.
func (c *Consolidator) unrelated(op Op) bool {
	r := c.recordByID(op.ID)
	return r != nil && similarity(op.Text, r.Text) < 0.2 // not the key: the model copies it
}

// restates reports a supersede that says what its target already says.
func (c *Consolidator) restates(op Op) bool {
	r := c.recordByID(op.ID)
	return r != nil && similarity(op.Text, r.Text) >= 0.6
}

// rewords reports an update whose stronger source would replace the wording
// of a record that says something else.
func (c *Consolidator) rewords(op Op) bool {
	r := c.recordByID(op.ID)
	return r != nil && r.Source != "user" && similarity(op.Text+" "+op.Key, r.Text+" "+r.Key) < 0.5
}

// similarity is the share of the smaller text's content stems the other has.
func similarity(x, y string) float64 {
	a := contentStems(strings.ReplaceAll(x, "-", " "))
	b := contentStems(strings.ReplaceAll(y, "-", " "))
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for w := range a {
		if b[w] {
			inter++
		}
	}
	return float64(inter) / float64(min(len(a), len(b)))
}

// contentStems is the set of stems of a text's content words. "him" and
// "always" say nothing about which advice it is.
func contentStems(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range tokens(s) {
		if len(w) > 2 && !stopwords[w] && !adviceFiller[w] {
			out[stem(w)] = true
		}
	}
	return out
}

var adviceFiller = map[string]bool{"him": true, "his": true, "always": true, "never": true, "not": true, "don": true, "dont": true, "avoid": true, "use": true, "make": true, "sure": true, "every": true, "any": true, "should": true, "must": true, "only": true, "exactly": true, "user": true, "them": true, "they": true, "when": true}
