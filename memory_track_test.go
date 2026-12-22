package axon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Tests never read the user's real memory.
func TestMain(m *testing.M) {
	// A test must not find or talk to this computer's own daemon.
	for k, v := range map[string]string{"AXON_ENVS": "off", "AXON_ENV_NEIGHBOURS": "off", "AXON_ENV_LISTEN": "127.0.0.1:1"} {
		_ = os.Setenv(k, v)
	}
	dir, _ := os.MkdirTemp("", "axon-mem")
	os.Setenv("AXON_MEMORY", filepath.Join(dir, "none.jsonl"))
	os.Setenv("AXON_RECORDS", filepath.Join(dir, "records")) // not the lab's real database
	retryWaitScale = 1000                                    // retries wait ms, not seconds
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
