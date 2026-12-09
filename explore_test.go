package axon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFlexIntUnmarshalJSON(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{`12`, 12},
		{`"12"`, 12},
		{`"12-15"`, 12},
		{`"12:4"`, 12},
		{`12.0`, 12},
		{`null`, 0},
		{`""`, 0},
	}
	for _, tc := range cases {
		var f flexInt
		if err := json.Unmarshal([]byte(tc.in), &f); err != nil {
			t.Errorf("unmarshal %s: %v", tc.in, err)
			continue
		}
		if int(f) != tc.want {
			t.Errorf("unmarshal %s = %d, want %d", tc.in, f, tc.want)
		}
	}

	var bad flexInt
	if err := json.Unmarshal([]byte(`"notanumber"`), &bad); err == nil {
		t.Errorf("expected error for non-numeric flexInt")
	}
}

func TestVerifyFactsAndFormatExplore(t *testing.T) {
	dir := t.TempDir()
	src := "package demo\n\nfunc Add(a, b int) int {\n\treturn a + b\n}\n"
	_ = os.WriteFile(filepath.Join(dir, "math.go"), []byte(src), 0o644)

	ws := &Session{Cwd: dir}
	raw := exploreReport{
		Facts: []exploreFact{
			{Path: "math.go", StartLine: 3, EndLine: 4, Quote: "func Add(a, b int) int {", Claim: "defines Add"},
			{Path: "math.go", StartLine: 1, EndLine: 2, Quote: "nonexistent quote", Claim: "hallucinated"},
			{Path: "missing.go", StartLine: 1, EndLine: 1, Quote: "x", Claim: "missing file"},
		},
	}

	verified, rejected := verifyFacts(ws, raw.Facts)
	if len(verified) != 1 || len(rejected) != 2 {
		t.Fatalf("verifyFacts = (%d verified, %d rejected), want (1, 2)", len(verified), len(rejected))
	}
	if verified[0].start != 3 {
		t.Fatalf("verified start = %d, want 3", verified[0].start)
	}

	out := formatExplore("where is Add?", verified, rejected, &raw, "", 1, "test-explorer")
	if !strings.Contains(out, "math.go:3") || !strings.Contains(out, "defines Add") {
		t.Fatalf("unexpected formatExplore output:\n%s", out)
	}
}

func TestExplorePoolFailoverAndCircuitBreaker(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a\n\nconst Version = \"1.0\"\n"), 0o644)

	failModel := &funcModel{fn: func(_ context.Context, _ Request) (*Msg, error) {
		return nil, errors.New("rate limited")
	}}
	okModel := &funcModel{fn: func(_ context.Context, _ Request) (*Msg, error) {
		return &Msg{
			Role: "assistant",
			ToolCalls: []ToolCall{{
				ID: "rep1",
				Function: struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				}{
					Name:      "report",
					Arguments: `{"facts":[{"path":"a.go","start_line":3,"end_line":3,"quote":"const Version = \"1.0\"","claim":"sets version"}]}`,
				},
			}},
		}, nil
	}}

	s := newTestSession(t)
	s.Cwd = dir
	a := &Agent{
		session:   s,
		settings:  DefaultSettings(),
		explorers: []Model{failModel, okModel},
	}

	// First model fails, second succeeds
	out, err := a.explore(context.Background(), "what is Version?", []string{"a.go"})
	if err != nil {
		t.Fatalf("explore failover error: %v", err)
	}
	if !strings.Contains(out, `const Version = "1.0"`) {
		t.Fatalf("explore output missing verified quote:\n%s", out)
	}

	// When all explorers fail, exploreFailed circuit breaker trips
	a2 := &Agent{
		session:   s,
		settings:  DefaultSettings(),
		explorers: []Model{failModel},
	}
	if _, err := a2.explore(context.Background(), "q", nil); err == nil {
		t.Fatalf("expected error when all explorers fail")
	}
	if !a2.exploreFailed.Load() {
		t.Fatalf("expected exploreFailed circuit breaker to be set")
	}
	if _, err := a2.explore(context.Background(), "q2", nil); err == nil || !strings.Contains(err.Error(), "already failed") {
		t.Fatalf("expected circuit-breaker fast fail, got %v", err)
	}
}
