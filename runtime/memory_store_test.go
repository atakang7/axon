package axon

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Tests never read the user's real memory.
func TestMain(m *testing.M) {
	// A test must not find or talk to this computer's own daemon.
	for k, v := range map[string]string{"AXON_ENVS": "off", "AXON_ENV_NEIGHBOURS": "off", "AXON_ENV_LISTEN": "127.0.0.1:1"} {
		_ = os.Setenv(k, v)
	}
	dir, _ := os.MkdirTemp("", "axon-mem")
	os.Setenv("AXON_MEMORY", filepath.Join(dir, "none.jsonl"))
	retryWaitScale = 1000 // retries wait ms, not seconds
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func TestMemoryTrackRanksMergesAndSupersedes(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "m.jsonl")
	m, _ := OpenMemory(path, nil)
	m.Add(ctx, MemoryRecord{Kind: "rule", Key: "screenshots", Text: "Show real game screenshots, never hand rendered frames"})
	m.Add(ctx, MemoryRecord{Kind: "taste", Key: "answers", Text: "Very short answers"})
	if r, _ := m.Add(ctx, MemoryRecord{Kind: "rule", Key: "screenshots", Text: "show real game screenshots, never hand rendered frames", Evidence: "2026-12-03"}); !strings.Contains(r.Evidence, "2026-12-03") {
		t.Fatalf("a repeat did not merge: %+v", r)
	}
	if m.Len() != 2 {
		t.Fatalf("len = %d, want 2", m.Len())
	}
	m.Add(ctx, MemoryRecord{Kind: "taste", Key: "answers", Text: "Answers in one line"})
	m2, _ := OpenMemory(path, nil) // survives a restart
	hits := m2.Search(ctx, "how long should answers be", "", 5)
	if len(hits) != 1 || hits[0].Rec.Text != "Answers in one line" {
		t.Fatalf("newest user record should win: %+v", hits)
	}
	if b := MemoryBlock(m2.Search(ctx, "game screenshots", "", 5), 2000); !strings.Contains(b, "<AXON_MEMORY>") || !strings.Contains(b, "hand rendered") {
		t.Fatalf("block = %q", b)
	}
}

func TestDefaultMemoryPath(t *testing.T) {
	t.Setenv("AXON_MEMORY", "x.jsonl")
	if DefaultMemoryPath() != "x.jsonl" {
		t.Error("env override")
	}
	t.Setenv("AXON_MEMORY", "")
	t.Setenv("LOCALAPPDATA", "L")
	if DefaultMemoryPath() != filepath.Join("L", "axon", "memory.jsonl") {
		t.Error("localappdata")
	}
	t.Setenv("LOCALAPPDATA", "")
	if !strings.HasSuffix(DefaultMemoryPath(), filepath.Join(".local", "share", "axon", "memory.jsonl")) {
		t.Error("xdg fallback")
	}
}

func TestMemoryStoreFileErrors(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	p := filepath.Join(dir, "m.jsonl")
	os.WriteFile(p, []byte("not json\n{\"text\":\"no id\"}\n{\"id\":\"M1\",\"kind\":\"rule\",\"text\":\"Kept rule.\",\"status\":\"active\",\"scope\":\"global\"}\n"), 0o644)
	s, err := OpenMemory(p, nil)
	if err != nil || len(s.Records()) != 1 {
		t.Fatalf("%v %d", err, len(s.Records()))
	}
	if _, err := OpenMemory(dir, nil); err == nil {
		t.Error("a directory is not a store")
	}

	// a store whose parent is a file cannot write
	blocker := filepath.Join(dir, "file")
	os.WriteFile(blocker, nil, 0o644)
	// Linux refuses at open, Windows at the first write
	if bad, err := OpenMemory(filepath.Join(blocker, "m.jsonl"), nil); err == nil {
		if _, err := bad.Add(ctx, MemoryRecord{Kind: "rule", Text: "Something to keep."}); err == nil {
			t.Error("mkdir under a file")
		}
	}
	// a store whose path is a directory cannot append
	asDir := filepath.Join(dir, "d.jsonl")
	os.Mkdir(asDir, 0o755)
	s.path = asDir
	for name, err := range map[string]error{
		"merge-on-add": func() error {
			_, err := s.Add(ctx, MemoryRecord{Kind: "rule", Text: "Kept rule.", Scope: "global"})
			return err
		}(),
		"add": func() error { _, err := s.Add(ctx, MemoryRecord{Kind: "rule", Text: "Brand new."}); return err }(),
		"merge": func() error {
			_, err := s.Merge(ctx, "M1", MemoryRecord{Kind: "rule", Text: "Kept rule again."})
			return err
		}(),
		"supersede": func() error {
			_, err := s.Supersede(ctx, "M1", MemoryRecord{Kind: "rule", Text: "Kept rule, new."})
			return err
		}(),
	} {
		if err == nil {
			t.Errorf("%s: want a write error", name)
		}
	}
}

func TestMemoryPrepareAndReconcile(t *testing.T) {
	ctx := context.Background()
	s, _ := OpenMemory(filepath.Join(t.TempDir(), "m.jsonl"), nil)
	if _, err := s.Add(ctx, MemoryRecord{Text: "  "}); err == nil {
		t.Error("empty text")
	}
	if _, err := s.Add(ctx, MemoryRecord{Text: "<AXON_MEMORY> x"}); err == nil {
		t.Error("injected text")
	}
	if _, err := s.Merge(ctx, "M1", MemoryRecord{}); err == nil {
		t.Error("merge: empty text")
	}
	if _, err := s.Supersede(ctx, "M1", MemoryRecord{}); err == nil {
		t.Error("supersede: empty text")
	}
	n, err := s.Add(ctx, MemoryRecord{Kind: "name", Forms: []string{"leb"}, About: []string{"project:leblebi"}, Source: "test"})
	if err != nil || n.Text != `"leb" means project:leblebi` {
		t.Fatalf("%v %q", err, n.Text)
	}
	// another name for the same project sharing a form is the same memory
	m, _ := s.Add(ctx, MemoryRecord{Kind: "name", Forms: []string{" LEB ", "lb"}, About: []string{"project:leblebi"}, Source: "test", Evidence: "s#2"})
	if m.ID != n.ID || len(m.Forms) != 3 {
		t.Errorf("same name not merged: %+v", m)
	}
	if sameName(n, MemoryRecord{About: []string{"project:x"}, Forms: []string{"leb"}}) || sameName(n, MemoryRecord{About: []string{"project:leblebi"}, Forms: []string{"zz"}}) {
		t.Error("sameName")
	}

	inf, _ := s.Add(ctx, MemoryRecord{Kind: "rule", Key: "k", Text: "Prefer tabs over spaces here.", Source: "consolidator", Evidence: "a#1"})
	if _, err := s.Merge(ctx, "M404", MemoryRecord{Kind: "rule", Text: "x y z"}); err == nil {
		t.Error("merge into nothing")
	}
	got, err := s.Merge(ctx, inf.ID, MemoryRecord{Kind: "rule", Text: "Tabs, not spaces, always.", Source: "user", Quote: "TABS", Confidence: 1, AppliesWhen: "code", Evidence: "b#2"})
	if err != nil || got.Text != "Tabs, not spaces, always." || got.Quote != "TABS" || got.Evidence != "a#1; b#2" || got.AppliesWhen != "code" {
		t.Errorf("stronger source wins the wording: %+v %v", got, err)
	}
	if _, err := s.Supersede(ctx, inf.ID, MemoryRecord{Kind: "rule", Text: "Spaces after all.", Source: "consolidator"}); err == nil {
		t.Error("an inference replaced the user's words")
	}
	if _, err := s.Supersede(ctx, "M404", MemoryRecord{Kind: "rule", Text: "x y z"}); err == nil {
		t.Error("supersede nothing")
	}
	sup, err := s.Supersede(ctx, inf.ID, MemoryRecord{Kind: "rule", Text: "Spaces after all, two of them.", Source: "user"})
	if err != nil || sup.Key != "k" || sup.Supersedes != inf.ID {
		t.Errorf("%+v %v", sup, err)
	}

	// same key from a weaker source is disputed
	s.Add(ctx, MemoryRecord{Kind: "rule", Key: "fmt", Text: "Run gofmt before commits.", Source: "user"})
	d, _ := s.Add(ctx, MemoryRecord{Kind: "rule", Key: "fmt", Text: "Skip formatting entirely now.", Source: "worker"})
	if d.Status != "disputed" {
		t.Errorf("weaker same-key record: %s", d.Status)
	}
	if !strings.Contains(embedText(MemoryRecord{Kind: "name", Key: "k", Text: "t", AppliesWhen: "ui", Forms: []string{"a", "b"}}), "[called a, b]") {
		t.Error("embedText")
	}
	if !quotesInjected("<CONTEXT>x</CONTEXT>") || quotesInjected("<b>x</b>") {
		t.Error("quotesInjected")
	}
}

func TestMemoryIDsDoNotCollide(t *testing.T) {
	s, _ := OpenMemory(filepath.Join(t.TempDir(), "m.jsonl"), nil)
	now := time.Now().UnixNano() / 1e6
	for ms := now; ms < now+5000; ms++ {
		id := "M" + itoa64(ms)
		s.recs[id] = &MemoryRecord{ID: id}
	}
	if id := s.newID(); s.recs[id] != nil || !strings.HasSuffix(id, "x") {
		t.Errorf("newID = %s", id)
	}
}

func itoa64(n int64) string { b, _ := json.Marshal(n); return string(b) }

func embeddingServer(t *testing.T, h http.HandlerFunc) *Embedder {
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &Embedder{BaseURL: srv.URL, APIKey: "k", Model: "m", Dims: 2, http: srv.Client()}
}

func TestEmbedder(t *testing.T) {
	if NewEmbedder(Settings{}) != nil {
		t.Error("no provider")
	}
	e := NewEmbedder(Settings{Providers: map[string]Endpoint{"openrouter": {APIKey: "k"}}})
	if e == nil || e.BaseURL != "https://openrouter.ai/api/v1" {
		t.Fatalf("%+v", e)
	}
	if e := NewEmbedder(Settings{Providers: map[string]Endpoint{"openrouter": {APIKey: "k", BaseURL: "http://h/v1/"}}}); e.BaseURL != "http://h/v1" {
		t.Errorf("%s", e.BaseURL)
	}
	ctx := context.Background()
	for name, h := range map[string]http.HandlerFunc{
		"api error": func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(`{"error":{"message":"quota"}}`)) },
		"empty":     func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(`{"data":[]}`)) },
		"not json":  func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(`<html>`)) },
	} {
		if _, err := embeddingServer(t, h).One(ctx, "x"); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	down := &Embedder{BaseURL: "http://127.0.0.1:1", http: http.DefaultClient}
	if _, err := down.One(ctx, "x"); err == nil {
		t.Error("connection refused")
	}
	if _, err := (&Embedder{BaseURL: "http://bad host", http: http.DefaultClient}).One(ctx, "x"); err == nil {
		t.Error("bad url")
	}
}

func TestMemorySearchRanksWithVectors(t *testing.T) {
	ctx := context.Background()
	// "ui" texts point one way, everything else the other
	e := embeddingServer(t, func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Input string }
		json.NewDecoder(r.Body).Decode(&in)
		v := []float32{0, 1}
		if strings.Contains(strings.ToLower(in.Input), "ui") {
			v = []float32{1, 0}
		}
		json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"embedding": v}}})
	})
	s, _ := OpenMemory(filepath.Join(t.TempDir(), "m.jsonl"), e)
	add := func(r MemoryRecord) { r.Source = "test"; s.Add(ctx, r) }
	add(MemoryRecord{Kind: "taste", Key: "ui", Text: "Premium UI only.", About: []string{"project:p"}})
	add(MemoryRecord{Kind: "rule", Key: "go", Text: "Run go vet always.", About: []string{"user"}})
	add(MemoryRecord{Kind: "verdict", Key: "v", Text: "Other UI verdict.", About: []string{"project:other"}})
	add(MemoryRecord{Kind: "fact", Key: "f", Text: "A far fact.", About: []string{"project:p"}})
	add(MemoryRecord{Kind: "fact", Key: "t", Text: "UI task note.", Scope: "task:1"})
	s.Add(ctx, MemoryRecord{Kind: "fact", Key: "old", Text: "Old UI fact.", Source: "worker", CreatedAt: 1, About: []string{"project:q"}})
	hits := s.Search(ctx, "make the UI nicer", "p", 1)
	if len(hits) != 1 || hits[0].Rec.Key != "ui" {
		for _, h := range hits {
			t.Logf("%s %.2f", h.Rec.Key, h.Score)
		}
		t.Fatalf("hits %d", len(hits))
	}
	if all := s.Search(ctx, "make the UI nicer", "p", 0); len(all) != 2 || all[1].Rec.Key != "old" {
		t.Errorf("the old worker fact decays below the fresh one; unrelated, task and other-project verdict records are out: %d", len(all))
	}
}

func TestMemorySearchToolAndInjection(t *testing.T) {
	ctx := context.Background()
	s, _ := OpenMemory(filepath.Join(t.TempDir(), "m.jsonl"), nil)
	tool := MemorySearchTool(s, "p")
	for _, raw := range []string{`{`, `{"query":" "}`} {
		if _, err := tool.Fn(ctx, json.RawMessage(raw)); err == nil {
			t.Errorf("%s: want error", raw)
		}
	}
	if out, _ := tool.Fn(ctx, json.RawMessage(`{"query":"tabs"}`)); out != "no memory bears on this" {
		t.Error(out)
	}
	for i := range 12 {
		s.Add(ctx, MemoryRecord{Kind: "rule", Key: "tabs" + itoa64(int64(i)), Text: "Use tabs in file " + itoa64(int64(i)) + ".", Source: "user"})
	}
	out, _ := tool.Fn(ctx, json.RawMessage(`{"query":"tabs file","k":50}`))
	if n := strings.Count(out, "\n[M"); n != 10 {
		t.Errorf("k is capped at 10: %d\n%s", n, out)
	}
	if out := MemoryBlock([]MemoryHit{{Rec: &MemoryRecord{Text: strings.Repeat("x", 100)}}}, 10); strings.Contains(out, "xxx") {
		t.Error("a line over the budget is left out")
	}

	a := &Agent{session: newTestSession(t), settings: DefaultSettings()}
	if a.injectMemory(ctx, "hi") != "hi" {
		t.Error("no memory")
	}
	a.memory.store = s
	a.session.Turn = 2
	if a.injectMemory(ctx, "tabs file") != "tabs file" {
		t.Error("only the first turn")
	}
	a.session.Turn = 1
	if a.injectMemory(ctx, "zzz qqq") != "zzz qqq" {
		t.Error("nothing relevant")
	}
	a.settings.Review.Contract = "CONTRACT.md"
	if got := a.injectMemory(ctx, "tabs file"); !strings.Contains(got, "## Applied Memory") || !strings.HasSuffix(got, "\n\ntabs file") {
		t.Errorf("%s", got)
	}
}

func TestRewriteMemory(t *testing.T) {
	dir := t.TempDir()
	if _, err := RewriteMemory(filepath.Join(dir, "none"), nil); err == nil {
		t.Error("missing file")
	}
	p := filepath.Join(dir, "m.jsonl")
	os.WriteFile(p, []byte("old\n"), 0o644)
	bak, err := RewriteMemory(p, []MemoryRecord{{ID: "M1", Text: "a"}})
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(bak); string(b) != "old\n" {
		t.Error("backup")
	}
	if b, _ := os.ReadFile(p); !strings.Contains(string(b), `"id":"M1"`) {
		t.Error("rewrite")
	}
	if _, err := RewriteMemory(p, []MemoryRecord{{Vector: []float32{float32(math.NaN())}}}); err == nil {
		t.Error("unmarshalable record")
	}
}
