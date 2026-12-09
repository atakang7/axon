package axon

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Consolidation (ORCHESTRATOR.md, rule 3): memory is written off the hot path,
// over a finished slice of transcript, with attention.
//
//   transcript ─┬─ code: names the user used and never corrected ─┐
//               └─ signal? ─ model: extract + reconcile ops ──────┤
//                                                                  ▼
//                     verify by code (quote in the cited message, entities
//                     exist, ids shown) ─▶ add | update | supersede | noop
//
// The model sees the live records that could already say the same thing and
// answers per record: add, update <id> (said again: one record, more
// support), supersede <id> (the user changed their mind), noop. That step is
// what stops the triplicates v1 had. Store gates decide status: the user's
// own words are active at once, an inference waits for a second session.

// TranscriptMsg is one message of a transcript slice.
type TranscriptMsg struct {
	Role string `json:"role"` // user | assistant
	Text string `json:"text"`
}

// Transcript is a slice of one session.
type Transcript struct {
	Session string          `json:"session"` // episode id: "session:<file>"
	Project string          `json:"project"` // project:<id> the session worked in, if any
	Msgs    []TranscriptMsg `json:"msgs"`
}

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

const consolidatePrompt = `You maintain the long-term memory of one user, Atakan, about how he works and what he means. Read the transcript slice and the existing records, and write memory operations.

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

const judgePrompt = `You check memory candidates from a chat with Atakan. Each candidate shows what he said and what would be stored about it.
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
			fmt.Fprintf(&b, "[%d] Atakan: %s\n", i, clip(m.Text, 700))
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

// LoadTranscript reads an axon session file (JSON) or a Claude Code log
// (JSONL) as a transcript. Tool output and system text are left out.
func LoadTranscript(path string, w *World) (Transcript, error) {
	f, err := os.Open(path)
	if err != nil {
		return Transcript{}, err
	}
	defer f.Close()
	t := Transcript{Session: "session:" + strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))}
	var cwd string
	if strings.HasSuffix(path, ".jsonl") {
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<20), 1<<26)
		for sc.Scan() {
			var d struct {
				Type    string `json:"type"`
				Cwd     string `json:"cwd"`
				Message struct {
					Content json.RawMessage `json:"content"`
				} `json:"message"`
			}
			if json.Unmarshal(sc.Bytes(), &d) != nil || (d.Type != "user" && d.Type != "assistant") {
				continue
			}
			if cwd == "" {
				cwd = d.Cwd
			}
			if text := contentText(d.Message.Content); text != "" && !strings.HasPrefix(text, "<") {
				t.Msgs = append(t.Msgs, TranscriptMsg{Role: d.Type, Text: text})
			}
		}
	} else {
		var s struct {
			Cwd      string `json:"cwd"`
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(bufio.NewReader(f)).Decode(&s); err != nil {
			return t, err
		}
		cwd = s.Cwd
		for _, m := range s.Messages {
			if (m.Role == "user" || m.Role == "assistant") && strings.TrimSpace(m.Content) != "" {
				t.Msgs = append(t.Msgs, TranscriptMsg{Role: m.Role, Text: m.Content})
			}
		}
	}
	if w != nil && cwd != "" {
		t.Project = w.projectFor(cwd)
	}
	return t, nil
}

// contentText is a message's plain text: a string, or the text parts of a
// list (tool calls and results are dropped).
func contentText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	json.Unmarshal(raw, &parts)
	var b []string
	for _, p := range parts {
		if p.Type == "text" && strings.TrimSpace(p.Text) != "" {
			b = append(b, p.Text)
		}
	}
	return strings.TrimSpace(strings.Join(b, "\n"))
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

var adviceFiller = map[string]bool{"him": true, "his": true, "always": true, "never": true, "not": true, "don": true, "dont": true, "avoid": true, "use": true, "make": true, "sure": true, "every": true, "any": true, "should": true, "must": true, "only": true, "exactly": true, "atakan": true, "user": true, "them": true, "they": true, "when": true}
