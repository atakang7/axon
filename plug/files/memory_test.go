package files

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	axon "github.com/atakang7/axon/v2/runtime"
)

func TestMemoryPath(t *testing.T) {
	var s axon.Settings
	t.Setenv("AXON_MEMORY", "x.jsonl")
	if got := MemoryPath(s); got != "x.jsonl" {
		t.Errorf("AXON_MEMORY gave %q", got)
	}
	s.Memory.Path = "set.jsonl"
	if got := MemoryPath(s); got != "set.jsonl" {
		t.Errorf("memory.path gave %q", got)
	}
	s.Memory.Path = ""
	t.Setenv("AXON_MEMORY", "")
	t.Setenv("LOCALAPPDATA", "L")
	if got := MemoryPath(s); got != filepath.Join("L", "axon", "memory.jsonl") {
		t.Errorf("LOCALAPPDATA gave %q", got)
	}
	t.Setenv("LOCALAPPDATA", "")
	if got := MemoryPath(s); !strings.HasSuffix(got, filepath.Join(".local", "share", "axon", "memory.jsonl")) {
		t.Errorf("without any setting it gave %q", got)
	}
}

func TestMemoryKeepsTheNewestOfEachRecord(t *testing.T) {
	ctx := context.Background()
	m := Memory(filepath.Join(t.TempDir(), "new", "m.jsonl"))
	if recs, err := m.Load(ctx); err != nil || len(recs) != 0 {
		t.Fatalf("a missing file gave %v, %v", recs, err)
	}
	if err := m.Write(ctx, axon.MemoryRecord{ID: "M1", Text: "old"}, axon.MemoryRecord{ID: "M2", Text: "two"}); err != nil {
		t.Fatal(err)
	}
	f, _ := os.OpenFile(string(m), os.O_APPEND|os.O_WRONLY, 0)
	_, _ = f.WriteString("not json\n{\"text\":\"no id\"}\n")
	_ = f.Close()
	if err := m.Write(ctx, axon.MemoryRecord{ID: "M1", Text: "new"}); err != nil {
		t.Fatal(err)
	}
	recs, err := m.Load(ctx)
	if err != nil || len(recs) != 2 || recs[0].Text != "new" || recs[1].Text != "two" {
		t.Errorf("Load = %+v, %v", recs, err)
	}
}

func TestMemoryFileErrors(t *testing.T) {
	ctx, dir := context.Background(), t.TempDir()
	if _, err := Memory(dir).Load(ctx); err == nil {
		t.Error("read a folder as a memory")
	}
	blocker := filepath.Join(dir, "file")
	if err := os.WriteFile(blocker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for name, m := range map[string]Memory{"a folder": Memory(dir), "a file's child": Memory(filepath.Join(blocker, "m.jsonl"))} {
		if err := m.Write(ctx, axon.MemoryRecord{ID: "M1"}); err == nil {
			t.Errorf("wrote to %s", name)
		}
	}
	ok := Memory(filepath.Join(dir, "m.jsonl"))
	if err := ok.Write(ctx, axon.MemoryRecord{ID: "M1"}, axon.MemoryRecord{ID: "M2", Vector: []float32{float32(math.NaN())}}); err == nil {
		t.Error("wrote a record that has no JSON")
	}
	if recs, _ := ok.Load(ctx); len(recs) != 0 {
		t.Errorf("a refused write left %+v behind", recs)
	}
}
