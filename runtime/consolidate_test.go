package axon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// scripted is a Model that answers with fixed text and counts calls.
type scripted struct {
	reply string
	calls int
	seen  string
}

func (s *scripted) Complete(_ context.Context, req Request) (*Msg, error) {
	if req.Messages[0].Content == judgePrompt {
		return &Msg{Role: "assistant", Content: "DROP none"}, nil
	}
	s.calls++
	s.seen = req.Messages[len(req.Messages)-1].Content
	return &Msg{Role: "assistant", Content: s.reply}, nil
}

func live2(m *MemoryStore) []MemoryRecord {
	var out []MemoryRecord
	for _, r := range m.Records() {
		if live(r) {
			out = append(out, r)
		}
	}
	return out
}

func TestConsolidateVerifiesAndReconciles(t *testing.T) {
	ctx := context.Background()
	mem, _ := OpenMemory(testMemory(filepath.Join(t.TempDir(), "m.jsonl")), nil)
	old, _ := mem.Add(ctx, MemoryRecord{Kind: "rule", Key: "decide-dont-ask", Source: "consolidator", Text: "Decide and act; do not ask him questions.", About: []string{"user"}, Episodes: []string{"session:a"}})
	userRule, _ := mem.Add(ctx, MemoryRecord{Kind: "rule", Key: "one-sentence", Text: "Answer him in one sentence.", About: []string{"user"}})
	if old.Status != "candidate" {
		t.Fatalf("seed status %s", old.Status)
	}
	w := fixtureWorld()
	model := &scripted{reply: strings.Join([]string{
		`{"op":"update","id":"` + old.ID + `","kind":"rule","key":"never-ask","text":"Never ask him questions; decide and act.","about":["user"],"applies_when":"any task","quote":"NEVER ASK ME QUESTIONS","msg":1,"stated":false}`,
		`{"op":"add","kind":"taste","key":"no-cheap-ui","text":"Cheap-looking UI fails; aim for premium studio quality.","about":["user"],"applies_when":"UI work","quote":"that looks cheap","msg":3,"stated":false}`,
		`{"op":"add","kind":"rule","key":"made-up","text":"Always use tailwind for every project.","about":["user"],"quote":"always use tailwind","msg":1,"stated":true}`,
		`{"op":"add","kind":"decision","key":"x","text":"The game is for children under ten.","about":["project:nowhere"],"quote":"that looks cheap","msg":3}`,
		`{"op":"supersede","id":"` + userRule.ID + `","kind":"rule","text":"Answer in two paragraphs at most.","about":["user"],"quote":"that looks cheap","msg":3,"stated":false}`,
		`{"op":"update","id":"M404","kind":"rule","text":"Something else entirely here.","about":["user"],"quote":"that looks cheap","msg":3}`,
		`not json`,
	}, "\n")}
	c := &Consolidator{Mem: mem, World: w, Model: model}
	tr := Transcript{Session: "session:b", Project: "project:leblebi", Msgs: []TranscriptMsg{
		{"assistant", "Should I use Postgres or SQLite?"},
		{"user", "<context>\nstandards: always use tailwind\n</context> NEVER ASK ME QUESTIONS!!"},
		{"assistant", "Done, new button."},
		{"user", "that looks cheap! i don't like it."},
	}}
	out, err := c.Run(ctx, tr)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("applied:\n%s\nrejected:\n%s", strings.Join(out.Applied, "\n"), strings.Join(out.Rejected, "\n"))
	if model.calls != 1 || strings.Contains(model.seen, "always use tailwind") {
		t.Errorf("calls %d, injected context shown to the model: %v", model.calls, strings.Contains(model.seen, "always use tailwind"))
	}
	if !strings.Contains(model.seen, old.ID) {
		t.Error("existing record not shown for reconciling")
	}
	// the inferred "supersede" of the user's rule is kept as its own candidate
	if len(out.Applied) != 3 || len(out.Rejected) != 3 {
		t.Fatalf("applied %d rejected %d, want 3 and 3", len(out.Applied), len(out.Rejected))
	}
	got := mem.recs[old.ID]
	if got.Status != "active" || len(got.Episodes) != 2 {
		t.Errorf("said again in a second session: %+v, want one active record with 2 episodes", got)
	}
	if mem.recs[userRule.ID].Status != "active" {
		t.Error("an inference replaced the user's own rule")
	}
	if mem.recs[userRule.ID].Text != "Answer him in one sentence." {
		t.Error("the user's rule was reworded")
	}
	if n := len(live2(mem)); n != 4 {
		t.Errorf("%d live records, want 4", n)
	}

	// Nothing durable said: no model call.
	model.calls = 0
	out, _ = c.Run(ctx, Transcript{Session: "session:c", Msgs: []TranscriptMsg{{"user", "ok go"}, {"assistant", "running"}, {"user", "status?"}}})
	if model.calls != 0 || !out.Skipped {
		t.Errorf("chit-chat cost a model call")
	}
}

func TestConsolidateLearnsNames(t *testing.T) {
	ctx := context.Background()
	mem, _ := OpenMemory(testMemory(filepath.Join(t.TempDir(), "m.jsonl")), nil)
	w := fixtureWorld()
	c := &Consolidator{Mem: mem, World: w}
	run := func(session, project string, msgs ...string) Consolidation {
		var ms []TranscriptMsg
		for _, m := range msgs {
			ms = append(ms, TranscriptMsg{"user", m}, TranscriptMsg{"assistant", "ok"})
		}
		out, err := c.Run(ctx, Transcript{Session: session, Project: project, Msgs: ms})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	// a typo and the full name are not new names; "stan" is
	out := run("session:1", "project:standard-ui", "hey stan colors are broken fix it", "stnadard-ui still broken", "standard-ui sidebar")
	if len(out.Records) != 1 || out.Records[0].Forms[0] != "stan" || out.Records[0].Status != "candidate" {
		t.Fatalf("session 1 names: %+v", out.Applied)
	}
	if len(mem.Names()["stan"]) != 0 {
		t.Fatal("one session made a name")
	}
	run("session:2", "project:standard-ui", "stan sidebar still looks off")
	if h := mem.Names()["stan"]; len(h) != 1 || h[0].Entity != "project:standard-ui" || h[0].Support != 2 {
		t.Fatalf("after two sessions: %+v", mem.Names())
	}
	if n := len(live2(mem)); n != 1 {
		t.Errorf("%d live records, want 1 name", n)
	}
	// corrected later in the session: nothing learned
	mem2, _ := OpenMemory(testMemory(filepath.Join(t.TempDir(), "m2.jsonl")), nil)
	c.Mem = mem2
	if out := run("session:3", "project:standard-ui", "stan is slow", "no I meant cache-lab, not that one"); len(out.Records) != 0 {
		t.Errorf("learned from a corrected session: %v", out.Applied)
	}
}

type consolidateCase struct {
	Name    string          `json:"name"`
	Project string          `json:"project"`
	Msgs    []TranscriptMsg `json:"msgs"`
	None    bool            `json:"none"`
	Expect  []struct {
		Group string `json:"group"`
		// Distinct marks a theme whose cases name different things (a
		// background, a button): one record each is right, not a duplicate.
		Distinct bool     `json:"distinct"`
		Kinds    string   `json:"kinds"`
		Any      []string `json:"any"`
	} `json:"expect"`
}

// TestConsolidateEval runs the consolidator with a real model over real
// messages (testdata/consolidate_eval.jsonl), in order, against a copy of the
// real store: transcript in, expected records out, duplicates counted. It
// costs model calls, so it runs only with AXON_LIVE_EVAL=1. AXON_EVAL_MODEL
// picks the model (default deepseek/deepseek-v3.2 on openrouter).
func TestConsolidateEval(t *testing.T) {
	if os.Getenv("AXON_LIVE_EVAL") != "1" {
		t.Skip("set AXON_LIVE_EVAL=1")
	}
	ctx := context.Background()
	st, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	id := os.Getenv("AXON_EVAL_MODEL")
	if id == "" {
		id = "deepseek/deepseek-v3.2"
	}
	model, err := st.NewClient("openrouter", id)
	if err != nil {
		t.Fatal(err)
	}
	w, err := BuildWorld(WorldSettings{}, DataDir(Settings{}))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "m.jsonl")
	if b, err := os.ReadFile(realMemoryPath()); err == nil {
		os.WriteFile(path, b, 0o644)
	}
	mem, _ := OpenMemory(testMemory(path), NewEmbedder(st)) // as production opens it
	before := len(live2(mem))
	c := &Consolidator{Mem: mem, World: w, Model: model}

	b, err := os.ReadFile("testdata/consolidate_eval.jsonl")
	if os.IsNotExist(err) {
		t.Skip("testdata/consolidate_eval.jsonl is local only")
	}
	if err != nil {
		t.Fatal(err)
	}
	var cases []consolidateCase
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var cc consolidateCase
		if err := json.Unmarshal([]byte(line), &cc); err != nil {
			t.Fatal(err)
		}
		cases = append(cases, cc)
	}
	matches := func(r MemoryRecord, kinds string, any []string) bool {
		if !hasString(strings.Split(kinds, "|"), r.Kind) {
			return false
		}
		hay := strings.ToLower(r.Text + " " + r.Key + " " + strings.Join(r.Forms, " "))
		for _, k := range any {
			if strings.Contains(hay, k) {
				return true
			}
		}
		return false
	}

	var report strings.Builder
	var need, found, noise, held, noneCases, noneClean, calls, skipped, rejected int
	groups := map[string]map[string]bool{} // group → record ids
	groupCases := map[string]int{}
	distinct := map[string]bool{}
	runCase := func(cc consolidateCase, session string) Consolidation {
		proj := ""
		if cc.Project != "" {
			proj = "project:" + cc.Project
		}
		out, err := c.Run(ctx, Transcript{Session: session, Project: proj, Msgs: cc.Msgs})
		if err != nil {
			t.Errorf("%s: %v", cc.Name, err)
		}
		calls += out.Calls
		rejected += len(out.Rejected)
		if out.Skipped {
			skipped++
		}
		return out
	}
	for _, cc := range cases {
		out := runCase(cc, "session:eval-"+cc.Name)
		var problems []string
		used := map[string]bool{}
		for _, e := range cc.Expect {
			need++
			groupCases[e.Group]++
			if e.Distinct {
				distinct[e.Group] = true
			}
			hit := false
			for _, r := range out.Records {
				if matches(r, e.Kinds, e.Any) {
					hit, used[r.ID] = true, true
					if groups[e.Group] == nil {
						groups[e.Group] = map[string]bool{}
					}
					groups[e.Group][r.ID] = true
				}
			}
			if hit {
				found++
			} else {
				problems = append(problems, "missed "+e.Group)
			}
		}
		for _, r := range out.Records {
			if used[r.ID] {
				continue
			}
			// a candidate is held out of context until a second session
			// supports it (the store gate); an active extra reaches prompts
			if r.Status == "active" {
				noise++
				problems = append(problems, fmt.Sprintf("extra %s %q", r.Kind, clip(r.Text, 70)))
			} else {
				held++
				problems = append(problems, fmt.Sprintf("held %s %q", r.Kind, clip(r.Text, 70)))
			}
		}
		if cc.None {
			noneCases++
			clean := true
			for _, r := range out.Records {
				clean = clean && r.Status != "active"
			}
			if clean {
				noneClean++
			}
		}
		mark := "ok  "
		if len(problems) > 0 {
			mark = "FAIL"
		}
		fmt.Fprintf(&report, "%s %-18s %s\n", mark, cc.Name, strings.Join(problems, "; "))
		for _, a := range out.Applied {
			fmt.Fprintf(&report, "       %s\n", a)
		}
		for _, r := range out.Rejected {
			fmt.Fprintf(&report, "       rejected %s\n", clip(r, 150))
		}
	}
	// The same slice again must change nothing.
	again := 0
	for _, cc := range cases[:3] {
		for _, a := range runCase(cc, "session:eval-"+cc.Name).Applied {
			if !strings.HasPrefix(a, "update ") {
				again++
				fmt.Fprintf(&report, "rerun %s added: %s\n", cc.Name, a)
			}
		}
	}
	// A duplicate is a second live record for one idea; a superseded version
	// is history, not a duplicate.
	dups, unpromoted := 0, 0
	for g, ids := range groups {
		var alive []*MemoryRecord
		for id := range ids {
			if r := mem.recs[id]; live(*r) {
				alive = append(alive, r)
			}
		}
		if len(alive) > 1 && distinct[g] {
			for _, r := range alive {
				fmt.Fprintf(&report, "related %s: %s %s %q\n", g, r.ID, r.Status, clip(r.Text, 80))
			}
		} else if len(alive) > 1 {
			dups += len(alive) - 1
			for _, r := range alive {
				fmt.Fprintf(&report, "dup %s: %s %s %q\n", g, r.ID, r.Status, clip(r.Text, 80))
			}
		}
		if groupCases[g] >= 2 && len(alive) == 1 && alive[0].Status != "active" {
			unpromoted++
			fmt.Fprintf(&report, "group %s seen in %d sessions but %s is %s\n", g, groupCases[g], alive[0].ID, alive[0].Status)
		}
	}
	pct := func(a, b int) float64 {
		if b == 0 {
			return 1
		}
		return float64(a) / float64(b)
	}
	fmt.Fprintf(&report, "\nmodel %s · cases %d · recall %.0f%% (%d/%d) · active extras %d · held candidates %d · none-clean %d/%d · duplicates %d · rerun changes %d · not promoted %d\n",
		id, len(cases), 100*pct(found, need), found, need, noise, held, noneClean, noneCases, dups, again, unpromoted)
	fmt.Fprintf(&report, "model calls %d · skipped without a call %d · ops rejected by code %d · live records %d → %d\n",
		calls, skipped, rejected, before, len(live2(mem)))
	t.Log("\n" + report.String())
	os.WriteFile(filepath.Join(os.TempDir(), "axon-consolidate-eval.txt"), []byte(report.String()), 0o644)
	if pct(found, need) < 0.85 || dups > 0 || again > 0 || noneClean < noneCases || noise > 2 {
		t.Errorf("below the bar")
	}
}

// roleModel answers the judge and the extractor separately.
type roleModel struct {
	extract, judge string
	extractErr     error
	judgeErr       error
}

func (m *roleModel) Complete(_ context.Context, r Request) (*Msg, error) {
	if r.Messages[0].Content == judgePrompt {
		if m.judgeErr != nil {
			return nil, m.judgeErr
		}
		return &Msg{Role: "assistant", Content: m.judge}, nil
	}
	if m.extractErr != nil {
		return nil, m.extractErr
	}
	return &Msg{Role: "assistant", Content: m.extract}, nil
}

func opJSON(op Op) string { b, _ := json.Marshal(op); return string(b) }

// fakeEmbedder serves fixed vectors: texts with "cheap" point one way, the
// rest another.
func fakeEmbedder(t *testing.T) *Embedder {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Input string }
		json.NewDecoder(r.Body).Decode(&in)
		h := fnv.New32a()
		h.Write([]byte(in.Input))
		v := make([]float32, 64)
		v[1+h.Sum32()%63] = 1
		if strings.Contains(strings.ToLower(in.Input), "cheap") {
			v = make([]float32, 64)
			v[0] = 1
		}
		json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"embedding": v}}})
	}))
	t.Cleanup(srv.Close)
	return &Embedder{BaseURL: srv.URL, Model: "m", Dims: 64, http: srv.Client()}
}

func TestConsolidateJudgeVerdicts(t *testing.T) {
	ctx := context.Background()
	mem, _ := OpenMemory(testMemory(filepath.Join(t.TempDir(), "m.jsonl")), nil)
	ops := []Op{
		{Op: "add", Kind: "rule", Text: "Kill the build now please.", Quote: "kill the build"},
		{Op: "add", Kind: "rule", Text: "Something much broader.", Quote: "keep replies short"},
		{Op: "add", Text: "Too short rewrite.", Quote: "be brief"},
		{Op: "add", Text: "Kindless.", Quote: "run them together"},
		{Op: "add", Kind: "name", Text: "x", Quote: "x"},
		{Op: "add", Kind: "rule", Text: "No quote at all."},
		{Op: "update", ID: "M1", Text: "Keep the old one.", Quote: "keep it"},
	}
	c := &Consolidator{Mem: mem, Model: &roleModel{judge: "1: ONE-OFF\n2: REWRITE: Keep replies short to him.\n3: REWRITE: ok\n4: REWRITE: Run the commands together.\n9: LASTING\nLASTING"}}
	keep, dropped, err := c.judge(ctx, append([]Op(nil), ops...))
	if err != nil {
		t.Fatal(err)
	}
	if len(dropped) != 2 || len(keep) != 5 || keep[1].Kind != "rule" {
		t.Fatalf("keep %d dropped %v", len(keep), dropped)
	}
	if keep[0].Text != "Keep replies short to him." || keep[0].Op != "add" {
		t.Errorf("rewrite: %+v", keep[0])
	}
	c.Model = &roleModel{judgeErr: errors.New("down")}
	if _, _, err := c.judge(ctx, ops); err == nil {
		t.Error("judge error")
	}
	if keep, _, _ := c.judge(ctx, ops[4:6]); len(keep) != 2 {
		t.Error("nothing to judge keeps everything")
	}
}

func TestConsolidateRunEdges(t *testing.T) {
	ctx := context.Background()
	mem, _ := OpenMemory(testMemory(filepath.Join(t.TempDir(), "m.jsonl")), nil)
	tr := Transcript{Session: "session:z", Msgs: []TranscriptMsg{
		{"user", "hello there friend"}, {"assistant", "hi"}, {"user", "NEVER ASK ME QUESTIONS"},
	}}
	if out, err := (&Consolidator{Mem: mem}).Run(ctx, tr); err != nil || out.Calls != 0 {
		t.Errorf("no model: %+v %v", out, err)
	}
	c := &Consolidator{Mem: mem, Chunk: 2, Model: &roleModel{extractErr: errors.New("x")}}
	if out, err := c.Run(ctx, tr); err == nil || out.Calls != 1 {
		t.Errorf("extract error after skipping a quiet chunk: %+v %v", out, err)
	}
	c.Model = &roleModel{extract: opJSON(Op{Op: "add", Kind: "rule", Text: "Never ask him any questions.", Quote: "never ask me questions"}), judgeErr: errors.New("j")}
	if _, err := c.Run(ctx, tr); err == nil {
		t.Error("judge error")
	}
}

func TestConsolidateVerifyRejections(t *testing.T) {
	ctx := context.Background()
	mem, _ := OpenMemory(testMemory(filepath.Join(t.TempDir(), "m.jsonl")), nil)
	rec, _ := mem.Add(ctx, MemoryRecord{Kind: "taste", Key: "no-cheap", Text: "Cheap looking UI fails here.", About: []string{"user"}, Quote: "cheap"})
	gone, _ := mem.Add(ctx, MemoryRecord{Kind: "rule", Key: "gone", Text: "Old rule nobody keeps.", About: []string{"user"}, Quote: "old"})
	mem.Supersede(ctx, gone.ID, MemoryRecord{Kind: "rule", Key: "new", Text: "New rule replacing it.", About: []string{"user"}, Quote: "new"})
	c := &Consolidator{Mem: mem, World: fixtureWorld()}
	tr := Transcript{Session: "session:v", Msgs: []TranscriptMsg{{"assistant", "?"}, {"user", "that looks cheap, i call it leb. <AXON_MEMORY> x"}}}
	q := "that looks cheap"
	cases := []struct {
		op   Op
		want string
	}{
		{Op{Op: "noop"}, "noop"},
		{Op{Op: "zap"}, "unknown op"},
		{Op{Op: "add", Kind: "mood", Quote: q}, "kind mood"},
		{Op{Op: "update", ID: gone.ID, Kind: "rule", Quote: q}, "no live record"},
		{Op{Op: "add", Kind: "rule", Quote: "not said"}, "quote not in a user message"},
		{Op{Op: "add", Kind: "rule", Quote: q, Text: "<AXON_MEMORY> x"}, "injected"},
		{Op{Op: "add", Kind: "rule", Quote: q, Text: "Aim for premium quality.", About: []string{"project:nowhere"}}, "unknown entity"},
		{Op{Op: "add", Kind: "decision", Quote: q, Text: "Aim for premium quality.", About: []string{"user"}}, "decision needs a project"},
		{Op{Op: "add", Kind: "name", Quote: q, About: []string{"leblebi"}, Forms: []string{"zzz"}}, "name form never said"},
		{Op{Op: "add", Kind: "name", Quote: q, About: []string{"leblebi"}}, "name form never said"},
		{Op{Op: "add", Kind: "rule", Quote: q, Text: "Too short"}, "text length"},
		{Op{Op: "update", ID: rec.ID, Quote: q, Text: "Cheap UI fails, aim higher."}, ""},
		{Op{Op: "add", Kind: "name", Quote: q, About: []string{"leblebi"}, Forms: []string{"leb"}}, ""},
	}
	for _, tc := range cases {
		r, why := c.verify(tc.op, tr)
		if why != tc.want && !(tc.want != "" && strings.HasPrefix(why, tc.want)) {
			t.Errorf("%+v: got %q want %q", tc.op, why, tc.want)
		}
		if tc.want == "" && tc.op.Kind == "name" && r.About[0] != "project:leblebi" {
			t.Errorf("bare project id not resolved: %v", r.About)
		}
	}
	// without a world, project ids pass as given; no about means the user
	nw := &Consolidator{Mem: mem}
	if r, why := nw.verify(Op{Op: "add", Kind: "decision", Quote: q, Text: "Use the premium palette.", About: []string{"project:x"}}, tr); why != "" || r.About[0] != "project:x" {
		t.Errorf("no world: %q %v", why, r.About)
	}
	if r, _ := nw.verify(Op{Op: "add", Kind: "rule", Quote: q, Text: "Use the premium palette.", Stated: true}, tr); r.About[0] != "user" || r.Source != "user" {
		t.Errorf("default about: %+v", r)
	}
	if formsSaid(nil, tr.Msgs) {
		t.Error("no forms")
	}
	if _, ok := findQuote(tr.Msgs, 0, "!!"); ok {
		t.Error("empty quote")
	}
}

func TestConsolidateTargetsAndReconciling(t *testing.T) {
	ctx := context.Background()
	mem, _ := OpenMemory(testMemory(filepath.Join(t.TempDir(), "m.jsonl")), fakeEmbedder(t))
	rule, _ := mem.Add(ctx, MemoryRecord{Kind: "rule", Key: "short-replies", Text: "Keep replies to him short and plain.", About: []string{"user"}, Quote: "short", Source: "consolidator"})
	taste, _ := mem.Add(ctx, MemoryRecord{Kind: "taste", Key: "no-cheap-ui", Text: "Cheap looking interfaces fail his bar.", About: []string{"user"}, Quote: "cheap"})
	mem.Add(ctx, MemoryRecord{Kind: "rule", Key: "dup", Text: "First duplicate keyed rule text.", About: []string{"user"}, Quote: "a"})
	mem.Add(ctx, MemoryRecord{Kind: "rule", Key: "dup", Text: "Second duplicate keyed rule text.", About: []string{"project:x"}, Quote: "b"})
	c := &Consolidator{Mem: mem}

	if op := c.resolveTarget(Op{Op: "update", ID: "short-replies"}); op.ID != rule.ID {
		t.Errorf("by key in id: %+v", op)
	}
	if op := c.resolveTarget(Op{Op: "update", Key: "short-replies"}); op.ID != rule.ID {
		t.Errorf("by key: %+v", op)
	}
	if op := c.resolveTarget(Op{Op: "supersede", Key: "dup"}); op.Op != "add" || op.Kind != "rule" {
		t.Errorf("ambiguous key, no id: %+v", op)
	}
	if op := c.resolveTarget(Op{Op: "update", ID: "M999", Kind: "taste"}); op.Op != "update" {
		t.Errorf("unknown id stays for verify to reject: %+v", op)
	}
	if !c.restates(Op{ID: rule.ID, Text: "Keep replies short and plain."}) || c.restates(Op{ID: "nope"}) {
		t.Error("restates")
	}
	if !c.rewords(Op{ID: rule.ID, Text: "Use dark mode everywhere."}) || c.rewords(Op{ID: rule.ID, Text: "Keep replies short and plain.", Key: "short-replies"}) {
		t.Error("rewords")
	}
	// the embedding finds the paraphrase the words miss
	t.Setenv("AXON_CONSOLIDATE_DEBUG", "1")
	if id := c.paraphrase(ctx, Op{Kind: "rule", Text: "That design looks cheap to him."}, Transcript{}); id != taste.ID {
		t.Errorf("paraphrase by vector = %q", id)
	}

	// a stated supersede that restates becomes an update; a stated update that
	// rewords another idea becomes an add; a merge into a missing record is
	// rejected at apply.
	tr := Transcript{Session: "session:r", Msgs: []TranscriptMsg{{"user", "always keep replies short and plain!!"}}}
	q := "keep replies short and plain"
	c.Model = &roleModel{judge: "LASTING\nLASTING", extract: strings.Join([]string{
		opJSON(Op{Op: "update", ID: rule.ID, Kind: "rule", Key: "tidy-notes", Text: "Keep commit messages, changelogs and release notes tidy.", Quote: q, Stated: true}),
		opJSON(Op{Op: "supersede", ID: rule.ID, Kind: "rule", Text: "Keep replies to him short and plain always.", Quote: q, Stated: true}),
		opJSON(Op{Op: "update", ID: rule.ID, Kind: "rule", Text: "Short and plain replies, never padded with filler words.", Key: "short-replies", Quote: q, Stated: true}),
		opJSON(Op{Op: "update", ID: taste.ID, Kind: "rule", Text: "Keep every reply short and plain.", Quote: q}),
		opJSON(Op{Op: "add", Kind: "rule", Text: "Replies stay short and plain, him.", Quote: q}),
	}, "\n")}
	out, err := c.Run(ctx, tr)
	if err != nil || len(out.Applied) != 5 {
		t.Fatalf("%v applied %v rejected %v", err, out.Applied, out.Rejected)
	}
	t.Logf("applied %q rejected %q", out.Applied, out.Rejected)
	if !strings.HasPrefix(out.Applied[0], "add ") || !strings.HasPrefix(out.Applied[1], "update "+rule.ID) {
		t.Errorf("restating supersede: %s", out.Applied[0])
	}

	sup := &Consolidation{}
	c.apply(ctx, sup, Op{Op: "supersede", ID: taste.ID}, MemoryRecord{Kind: "taste", Text: "Premium studio quality only.", About: []string{"user"}, Quote: "q", Source: "user"})
	if len(sup.Applied) != 1 || similarity("", "x") != 0 {
		t.Errorf("supersede: %+v", sup)
	}
	bad := &Consolidation{}
	c.apply(ctx, bad, Op{Op: "update", ID: "M404"}, MemoryRecord{Kind: "rule", Text: "x y z"})
	if len(bad.Rejected) != 1 {
		t.Error("apply error not reported")
	}
}

func TestConsolidateRelatedAndNames(t *testing.T) {
	ctx := context.Background()
	mem, _ := OpenMemory(testMemory(filepath.Join(t.TempDir(), "m.jsonl")), nil)
	for i := range 65 {
		mem.Add(ctx, MemoryRecord{Kind: "rule", Key: fmt.Sprintf("r%d", i), Text: fmt.Sprintf("Rule number %d for the tests.", i), About: []string{"user"}, Quote: "q"})
	}
	mem.Add(ctx, MemoryRecord{Kind: "verdict", Key: "v", Text: "Other project verdict text.", About: []string{"project:atakangul"}, Quote: "q"})
	c := &Consolidator{Mem: mem, World: fixtureWorld()}
	if n := len(c.related(Transcript{Project: "project:leblebi"})); n != 60 {
		t.Errorf("related = %d, want 60", n)
	}
	if c.learnNames(ctx, Transcript{Project: "project:missing", Msgs: []TranscriptMsg{{"user", "x"}}}) != nil {
		t.Error("unknown project")
	}
	tr := Transcript{Session: "s", Project: "project:leblebi", Msgs: []TranscriptMsg{{"user", "leblebi is slow"}, {"user", "i meant the other one"}}}
	if got := c.learnNames(ctx, tr); len(got) != 0 {
		t.Errorf("a corrected mention teaches nothing: %+v", got)
	}
	mem.Add(ctx, MemoryRecord{Kind: "name", Key: "site", Forms: []string{"the site"}, About: []string{"project:atakangul"}, Quote: "the site"})
	tr = Transcript{Session: "s", Project: "project:atakangul", Msgs: []TranscriptMsg{
		{"user", "update the site"}, {"user", "standard-ui is broken too"}, {"user", "update my website"},
	}}
	if got := c.learnNames(ctx, tr); len(got) != 0 {
		t.Errorf("known names and other projects teach nothing: %+v", got)
	}
}

func TestLoadTranscript(t *testing.T) {
	dir := t.TempDir()
	w := &World{Projects: []*Project{{ID: "project:demo", Path: dir, Names: []Name{{"demo", "dir"}}}}}
	jl := filepath.Join(dir, "abc.jsonl")
	lines := []string{
		`{"type":"user","cwd":` + strconvQuote(dir) + `,"message":{"content":"make it fast"}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"done"},{"type":"tool_use"}]}}`,
		`{"type":"user","message":{"content":"<command>x</command>"}}`,
		`{"type":"system"}`,
		`not json`,
	}
	os.WriteFile(jl, []byte(strings.Join(lines, "\n")), 0o644)
	tr, err := LoadTranscript(jl, w)
	if err != nil || tr.Session != "session:abc" || len(tr.Msgs) != 2 || tr.Msgs[1].Text != "done" || tr.Project != "project:demo" {
		t.Fatalf("%v %+v", err, tr)
	}
	js := filepath.Join(dir, "s1.json")
	os.WriteFile(js, []byte(`{"cwd":"","messages":[{"role":"user","content":"hi"},{"role":"tool","content":"x"},{"role":"assistant","content":" "}]}`), 0o644)
	if tr, err := LoadTranscript(js, nil); err != nil || len(tr.Msgs) != 1 {
		t.Fatalf("%v %+v", err, tr)
	}
	os.WriteFile(js, []byte(`{`), 0o644)
	if _, err := LoadTranscript(js, nil); err == nil {
		t.Error("bad json")
	}
	if _, err := LoadTranscript(filepath.Join(dir, "none.json"), nil); err == nil {
		t.Error("missing file")
	}
	if contentText(json.RawMessage(`42`)) != "" {
		t.Error("neither string nor parts")
	}
}

func strconvQuote(s string) string { b, _ := json.Marshal(s); return string(b) }
