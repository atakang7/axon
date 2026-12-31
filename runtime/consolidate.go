package axon

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Consolidator turns transcripts into memory records.
type Consolidator struct {
	Mem   *MemoryStore
	World *World // nil: entity checks are skipped, no name learning
	Model Model  // nil: code-only (names)
	// Chunk is the most messages one model call reads (default 40).
	Chunk int
}

// Op is one proposed change, as the model writes it.
type Op struct {
	Op          string   `json:"op"` // add | update | supersede | noop
	ID          string   `json:"id,omitempty"`
	Kind        string   `json:"kind"`
	Key         string   `json:"key"`
	Text        string   `json:"text"`
	About       []string `json:"about"`
	Forms       []string `json:"forms,omitempty"`
	AppliesWhen string   `json:"applies_when,omitempty"`
	Quote       string   `json:"quote"`
	Msg         int      `json:"msg"`
	Stated      bool     `json:"stated"`
}

// Consolidation reports one run.
type Consolidation struct {
	Calls    int      // model calls made
	Skipped  bool     // no signal: no model call
	Applied  []string // "add M12 rule never-ask: ..."
	Rejected []string // "reason: op"
	Records  []MemoryRecord
}

// userSignal marks a user message that may carry something durable: a
// preference, a rule, a correction, a verdict. Without one, no model call.
var userSignal = regexp.MustCompile(`(?i)\b(always|never|don'?t|do not|dont|stop|prefer|i like|i love|i hate|i want|must|should|meant|mean|instead|remember|call|perfect|great|good|bad|cheap|ugly|wrong|approve|approved|nope|asla|hep|her zaman|istemiyorum|isterim|sevmedim|beğen|güzel|kötü|ucuz|berbat|yanlış)\b|!{2,}|(?-i:[A-ZİĞÜŞÖÇ]{4,} [A-ZİĞÜŞÖÇ]{4,})`)

// correction marks a user message that corrects what was understood.
var correction = regexp.MustCompile(`(?i)\b(i meant|not that one|wrong (project|repo|one)|başka proje|onu değil|yanlış proje)\b`)

var opKinds = map[string]bool{"rule": true, "taste": true, "verdict": true, "decision": true, "name": true}

const consolidatePrompt = `You maintain the long-term memory of one user, about how he works and what he means. Read the transcript slice and the existing records, and write memory operations.

Keep only what should change FUTURE work in OTHER sessions:
- rule: how to work with him ("never ask him questions; decide and act"), stated or clearly implied by his reaction.
- taste: a quality or design bar ("cheap-looking UI is a failure: ...").
- verdict: his judgement of a specific result in a project, with his words.
- decision: a durable fact or intent about a project ("the trading site is for his own decisions, not public").
- name: what he calls a project (forms: the words he uses).
How he wants work done (asking, answer length, speed, batching, cost, quality checks, git habits) is durable even when he says it in the middle of a task.
When he complains about one instance of a general taste ("that looks cheap"), keep the general taste ("Nothing should look cheap; premium feel") and update it on each new instance, rather than a record per instance.
Never keep: instructions for the task at hand ("fix the button", "stop the run", "use haiku for this test"), bug reports ("the sidebar looks off"), anything the assistant said, emotion or praise on its own ("I trust you", "I love you"), guesses about his mood, one-off urgency or impatience ("be fast", "taking forever"), clarifying what he meant for the current request ("i meant X").
Names: write a name record only when he says outright what a word means ("leb is leblebi"); never write rules about what he calls things (code learns names from usage).

Rules:
- quote: copy his exact words from ONE user message [n], unchanged spelling, 2-20 words; msg: that n.
- text: one imperative sentence in English, under 25 words, general (no details of this task).
- about: ["user"] for how he works in general, or ["<project id>"] from the ids given.
- applies_when: a few words: when to load it ("any task", "UI or visual design", "replying to him").
- stated: true only if he said the rule or fact himself as a general statement; false if you infer it from a reaction or correction.
- First compare with EVERY existing record. Same advice in other words, a stronger or angrier repeat, or a special case of it ("don't ask stupid questions", "too many questions" vs "never ask him questions"): {"op":"update","id":"<its id>",...} with the new quote. Only if he says the opposite of a record, or replaces it with a new version himself: {"op":"supersede","id":"<its id>",...}. A related but different idea is "add", never "supersede". Otherwise "add".
- One operation per idea; usually zero or one per message.

Answer with JSON objects, one per line, nothing else:
{"op":"add","kind":"rule","key":"never-ask-questions","text":"...","about":["user"],"applies_when":"any task","quote":"...","msg":3,"stated":true}
If nothing qualifies, answer NONE.`

// Run consolidates one transcript slice into the store.
func (c *Consolidator) Run(ctx context.Context, t Transcript) (Consolidation, error) {
	var out Consolidation
	msgs := make([]TranscriptMsg, len(t.Msgs))
	signal := false
	for i, m := range t.Msgs {
		msgs[i] = m
		if m.Role == "user" {
			msgs[i].Text = cleanUserText(m.Text)
			signal = signal || userSignal.MatchString(msgs[i].Text)
		}
	}
	t.Msgs = msgs

	for _, r := range c.learnNames(ctx, t) {
		c.apply(ctx, &out, Op{Op: "add", Kind: "name", Key: r.Key, About: r.About, Forms: r.Forms, Quote: r.Quote}, r)
	}
	if c.Model == nil {
		return out, nil
	}
	if !signal {
		out.Skipped = true
		return out, nil
	}
	n := c.Chunk
	if n <= 0 {
		n = 40
	}
	for start := 0; start < len(t.Msgs); start += n {
		end := min(start+n, len(t.Msgs))
		if !hasUserSignal(t.Msgs[start:end]) {
			continue
		}
		ops, err := c.extract(ctx, t, start, end)
		out.Calls++
		if err != nil {
			return out, err
		}
		ops, dropped, err := c.judge(ctx, ops)
		if err != nil {
			return out, err
		}
		out.Rejected = append(out.Rejected, dropped...)
		for _, op := range ops {
			op = c.resolveTarget(op)
			if op.Op == "supersede" && !op.Stated {
				op.Op = "add" // only the user changes their mind; an inference is a new idea
			}
			if (op.Op == "update" || op.Op == "supersede") && c.unrelated(op) {
				op.Op, op.ID = "add", "" // aimed at a record about something else
			}
			if op.Op == "supersede" && c.restates(op) {
				op.Op = "update" // same idea said again is support, not a change
			}
			if op.Op == "update" && op.Stated && c.rewords(op) {
				op.Op = "add" // the user's words would replace a different idea's
			}
			if op.Op == "add" && op.Kind != "name" {
				if id := c.paraphrase(ctx, op, t); id != "" {
					op.Op, op.ID = "update", id
				}
			}
			r, why := c.verify(op, t)
			if why != "" {
				out.Rejected = append(out.Rejected, why+": "+opLine(op))
				continue
			}
			c.apply(ctx, &out, op, r)
		}
	}
	return out, nil
}

const judgePrompt = `You check memory candidates from a chat with the user. Each candidate shows what he said and what would be stored about it.
First read only what he said and ask: would these words still apply next week, to other work? Ignore how the stored text generalizes them.
LASTING: yes. How he wants work done, a lasting taste, or a fact to keep. Mid-task, angry, in caps or with "don't"/"never" still counts. Examples: "STOP CHECKING WITH ME", "quit doing them one by one, run them together", "keep replies short", "that font looks cheap", "never touch my drafts", "always run the tests before you say done".
ONE-OFF: no. An order or report about the current run: stopping, cancelling, choosing something for this one, saying something is broken, clarifying what he meant, short reactions. Examples: "kill the build", "cancel the upload", "use sonnet for this one", "the header is broken fix it", "no I meant the other file", "ok", "so slow".
REWRITE: lasting words, but the stored text says something else or much more than he said. Then write after it one short sentence that says only what he said, as a rule for the assistant ("Keep commit messages short.").
Answer one line per candidate, in order: its number, a colon, and LASTING, ONE-OFF or REWRITE: <sentence>. Nothing else.`

var judgeLine = regexp.MustCompile(`(?i)(?:(\d+)\D{0,12}?)?\b(LASTING|ONE-OFF|REWRITE)\b:?[ \t]*([^\n]*)`)

// judge is the second, narrower model pass: it sees each candidate next to
// the words it came from and drops one-off task instructions the extractor
// took for lasting preferences. Names are learned by code and skip it. An
// answer it cannot read keeps everything (verify still guards the store).
func (c *Consolidator) judge(ctx context.Context, ops []Op) (keep []Op, dropped []string, err error) {
	var b strings.Builder
	var idx []int
	for i, op := range ops {
		if op.Kind == "name" || op.Quote == "" {
			continue
		}
		idx = append(idx, i)
		fmt.Fprintf(&b, "%d. he said: %q\n   would store: %q\n", len(idx), opLine1(op.Quote), opLine1(op.Text))
	}
	if len(idx) == 0 {
		return ops, nil, nil
	}
	reply, err := c.Model.Complete(ctx, Request{Messages: []Msg{
		{Role: "system", Content: judgePrompt},
		{Role: "user", Content: b.String()},
	}, MaxTokens: 300})
	if err != nil {
		return nil, nil, err
	}
	// a numbered verdict goes to that number; an unnumbered one by position.
	// A rewrite becomes an add of what he said; the paraphrase check then
	// folds it into the record it repeats, if there is one.
	drop := map[int]string{}
	for pos, m := range judgeLine.FindAllStringSubmatch(reply.Content, -1) {
		n := pos + 1
		if v, e := strconv.Atoi(m[1]); e == nil {
			n = v
		}
		if n < 1 || n > len(idx) {
			continue
		}
		i := idx[n-1]
		switch strings.ToUpper(m[2]) {
		case "ONE-OFF":
			drop[i] = "one-off"
		case "REWRITE":
			text := strings.Trim(strings.TrimSpace(m[3]), `"`)
			if len(strings.Fields(text)) < 3 {
				drop[i] = "unsupported"
				continue
			}
			ops[i].Op, ops[i].ID, ops[i].Text = "add", "", text
			if ops[i].Kind == "" {
				ops[i].Kind = "rule"
			}
		}
	}
	for i, op := range ops {
		if drop[i] != "" {
			dropped = append(dropped, "judged "+drop[i]+": "+opLine(op))
		} else {
			keep = append(keep, op)
		}
	}
	return keep, dropped, nil
}

func opLine1(s string) string { return strings.Join(strings.Fields(s), " ") }

func hasUserSignal(ms []TranscriptMsg) bool {
	for _, m := range ms {
		if m.Role == "user" && userSignal.MatchString(m.Text) {
			return true
		}
	}
	return false
}

func opLine(op Op) string {
	return fmt.Sprintf("%s %s %s %q (%q)", op.Op, op.Kind, op.Key, op.Text, op.Quote)
}

// extract asks the model for operations over messages [start, end).
func (c *Consolidator) extract(ctx context.Context, t Transcript, start, end int) ([]Op, error) {
	var b strings.Builder
	if t.Project != "" {
		fmt.Fprintf(&b, "Session worked in %s.\n", t.Project)
	}
	if c.World != nil {
		b.WriteString("Project ids: ")
		ids := make([]string, 0, len(c.World.Projects))
		for _, p := range c.World.Projects {
			ids = append(ids, p.ID)
		}
		b.WriteString(strings.Join(ids, ", ") + "\n")
	}
	b.WriteString("\nExisting records:\n")
	rel := c.related(t)
	if len(rel) == 0 {
		b.WriteString("(none)\n")
	}
	for _, r := range rel {
		fmt.Fprintf(&b, "%s | %s | %s | %s\n", r.ID, r.Kind, r.Key, clip(r.Text, 160))
	}
	b.WriteString("\nTranscript:\n")
	for i := start; i < end; i++ {
		m := t.Msgs[i]
		if m.Role == "user" {
			fmt.Fprintf(&b, "[%d] user: %s\n", i, clip(m.Text, 700))
		} else {
			fmt.Fprintf(&b, "[%d] assistant: %s\n", i, clip(strings.Join(strings.Fields(m.Text), " "), 200))
		}
	}
	reply, err := c.Model.Complete(ctx, Request{Messages: []Msg{
		{Role: "system", Content: consolidatePrompt},
		{Role: "user", Content: b.String()},
	}, MaxTokens: 4000})
	if err != nil {
		return nil, err
	}
	return parseOps(reply.Content), nil
}

// parseOps reads one JSON object per line; anything else is ignored.
func parseOps(s string) []Op {
	var ops []Op
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(line), ","))
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var op Op
		if json.Unmarshal([]byte(line), &op) == nil {
			op.Op, op.Kind = strings.ToLower(op.Op), strings.ToLower(op.Kind)
			ops = append(ops, op)
		}
	}
	return ops
}

// related is the live records the slice could repeat or change: global ones
// and the session project's, newest first, at most 60.
func (c *Consolidator) related(t Transcript) []MemoryRecord {
	var out []MemoryRecord
	for _, r := range c.Mem.Records() {
		if !live(r) || r.Kind == "verdict" && r.Scope != t.Project {
			continue
		}
		if r.Scope == "global" || (t.Project != "" && (r.Scope == t.Project || hasString(r.About, t.Project))) {
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	if len(out) > 60 {
		out = out[:60]
	}
	return out
}

// apply stores one verified op.
func (c *Consolidator) apply(ctx context.Context, out *Consolidation, op Op, r MemoryRecord) {
	var got MemoryRecord
	var err error
	switch op.Op {
	case "update":
		got, err = c.Mem.Merge(ctx, op.ID, r)
	case "supersede":
		got, err = c.Mem.Supersede(ctx, op.ID, r)
	default:
		got, err = c.Mem.Add(ctx, r)
	}
	if err != nil {
		out.Rejected = append(out.Rejected, err.Error()+": "+opLine(op))
		return
	}
	out.Applied = append(out.Applied, fmt.Sprintf("%s %s %s %s [%s] %s", op.Op, got.ID, got.Kind, got.Key, got.Status, clip(got.Text, 90)))
	out.Records = append(out.Records, got)
}

// learnNames finds what the user called the session's project, by code: a
// mention the assembler resolved confidently to the project the session then
// worked in, that is not already one of its names or a typo of one, and that
// no later message corrected. One session makes a candidate; a second makes
// it a name.
func (c *Consolidator) learnNames(ctx context.Context, t Transcript) []MemoryRecord {
	if c.World == nil || t.Project == "" {
		return nil
	}
	p := c.World.Project(t.Project)
	if p == nil {
		return nil
	}
	a := &Assembler{World: c.World, Mem: c.Mem}
	known := c.Mem.Names()
	seen := map[string]bool{}
	var out []MemoryRecord
	for i, m := range t.Msgs {
		if m.Role != "user" {
			continue
		}
		corrected := false
		for _, later := range t.Msgs[i+1:] {
			corrected = corrected || later.Role == "user" && correction.MatchString(later.Text)
		}
		if corrected {
			break
		}
		for _, ref := range a.Assemble(ctx, Turn{Message: m.Text}).Refs {
			if !ref.Confident() || len(ref.Candidates) == 0 {
				continue
			}
			top := ref.Candidates[0]
			form := strings.ToLower(strings.TrimSpace(ref.Mention))
			if top.Entity != p.ID || seen[form] || strings.HasPrefix(top.By, "url") || strings.HasPrefix(top.By, "path") || strings.ContainsAny(form, `/\.:`) {
				continue
			}
			if nameOf(p, form) || knownName(known[form], p.ID) {
				continue
			}
			seen[form] = true
			out = append(out, MemoryRecord{
				Kind: "name", Key: strings.ReplaceAll(form, " ", "-"), Forms: []string{form}, About: []string{p.ID},
				Quote: clip(m.Text, 120), Source: "consolidator", Evidence: fmt.Sprintf("%s#%d", t.Session, i), Episodes: []string{t.Session},
			})
		}
	}
	return out
}

// nameOf reports a form that is one of p's names, written another way or
// misspelled: not a new name.
func nameOf(p *Project, form string) bool {
	fc := strings.Join(tokens(form), "")
	for _, n := range p.Names {
		nc := strings.Join(tokens(n.Form), "")
		if fc == nc {
			return true
		}
		if !strings.HasPrefix(nc, fc) && editDistance(fc, nc, 3) <= 2 {
			return true
		}
	}
	return false
}

func knownName(hits []NameHit, entity string) bool {
	for _, h := range hits {
		if h.Entity == entity {
			return true
		}
	}
	return false
}
