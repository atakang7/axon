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
	mem, _ := OpenMemory(filepath.Join(t.TempDir(), "m.jsonl"), nil)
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
	mem, _ := OpenMemory(filepath.Join(t.TempDir(), "m.jsonl"), nil)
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
	mem, _ := OpenMemory(filepath.Join(t.TempDir(), "m.jsonl"), nil)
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
	mem, _ := OpenMemory(filepath.Join(t.TempDir(), "m.jsonl"), fakeEmbedder(t))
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
	mem, _ := OpenMemory(filepath.Join(t.TempDir(), "m.jsonl"), nil)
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
