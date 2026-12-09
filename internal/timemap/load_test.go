package timemap

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func makeTraceJSONL(start time.Time, model string) string {
	lines := []string{
		`{"time":"` + start.Format(time.RFC3339Nano) + `","kind":"run","run":{"model":"` + model + `","cwd":"/repo"}}`,
		`{"time":"` + start.Add(5*time.Millisecond).Format(time.RFC3339Nano) + `","kind":"turn_start","turn":1}`,
		`{"time":"` + start.Add(15*time.Millisecond).Format(time.RFC3339Nano) + `","kind":"api_call","turn":1}`,
		`{"time":"` + start.Add(115*time.Millisecond).Format(time.RFC3339Nano) + `","kind":"token","turn":1,"text":"ok"}`,
		`{"time":"` + start.Add(150*time.Millisecond).Format(time.RFC3339Nano) + `","kind":"usage","turn":1,"usage":{"prompt_tokens":50,"completion_tokens":10,"cost":0.0005}}`,
		`{"time":"` + start.Add(200*time.Millisecond).Format(time.RFC3339Nano) + `","kind":"turn_end","turn":1}`,
	}
	return strings.Join(lines, "\n") + "\n"
}

func TestLoadDirCachingFilteringAndInvalidation(t *testing.T) {
	dir := t.TempDir()
	cachePath := filepath.Join(dir, "cache", "timemap-cache.json")

	t1 := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 9, 9, 0, 0, 0, time.UTC)
	p1 := filepath.Join(dir, "a.jsonl")
	p2 := filepath.Join(dir, "b.jsonl")
	if err := os.WriteFile(p1, []byte(makeTraceJSONL(t1, "model-a")), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p2, []byte(makeTraceJSONL(t2, "model-b")), 0o644); err != nil {
		t.Fatal(err)
	}
	// Non-jsonl file should be ignored.
	_ = os.WriteFile(filepath.Join(dir, "ignore.txt"), []byte("not a trace"), 0o644)

	// Set older modtime on p1 to test `since` filter.
	oldTime := time.Now().Add(-48 * time.Hour)
	_ = os.Chtimes(p1, oldTime, oldTime)

	// 1. Load all -> populates cache, returns sorted by Start.
	runs, err := LoadDir(dir, time.Time{}, cachePath)
	if err != nil {
		t.Fatalf("LoadDir failed: %v", err)
	}
	if len(runs) != 2 || runs[0].Model != "model-a" || runs[1].Model != "model-b" {
		t.Fatalf("unexpected runs: %+v", runs)
	}
	if _, err := os.Stat(cachePath); err != nil {
		t.Fatalf("expected cache file to be written: %v", err)
	}

	// 2. Load with `since` = 24h ago -> only p2 returned (from cache).
	recent, err := LoadDir(dir, time.Now().Add(-24*time.Hour), cachePath)
	if err != nil {
		t.Fatalf("LoadDir recent failed: %v", err)
	}
	if len(recent) != 1 || recent[0].Model != "model-b" {
		t.Fatalf("expected only model-b, got %+v", recent)
	}

	// 3. Modify p2 -> cache entry invalidated and re-parsed.
	if err := os.WriteFile(p2, []byte(makeTraceJSONL(t2, "model-b-updated")), 0o644); err != nil {
		t.Fatal(err)
	}
	updated, err := LoadDir(dir, time.Now().Add(-24*time.Hour), cachePath)
	if err != nil {
		t.Fatalf("LoadDir after update failed: %v", err)
	}
	if len(updated) != 1 || updated[0].Model != "model-b-updated" {
		t.Fatalf("expected re-parsed model-b-updated, got %+v", updated)
	}

	// 4. Corrupt cache file is safely ignored and rebuilt.
	if err := os.WriteFile(cachePath, []byte("{corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	rebuilt, err := LoadDir(dir, time.Time{}, cachePath)
	if err != nil || len(rebuilt) != 2 {
		t.Fatalf("LoadDir with corrupt cache failed: len=%d err=%v", len(rebuilt), err)
	}
}
