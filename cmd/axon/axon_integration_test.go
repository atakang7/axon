package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeSampleTrace(t *testing.T, path string) {
	t.Helper()
	t0 := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	lines := []string{
		`{"time":"` + t0.Format(time.RFC3339Nano) + `","kind":"run","run":{"model":"test-model","cwd":"/tmp/demo"}}`,
		`{"time":"` + t0.Add(10*time.Millisecond).Format(time.RFC3339Nano) + `","kind":"turn_start","turn":1}`,
		`{"time":"` + t0.Add(20*time.Millisecond).Format(time.RFC3339Nano) + `","kind":"api_call","turn":1}`,
		`{"time":"` + t0.Add(120*time.Millisecond).Format(time.RFC3339Nano) + `","kind":"token","turn":1,"text":"hi"}`,
		`{"time":"` + t0.Add(200*time.Millisecond).Format(time.RFC3339Nano) + `","kind":"usage","turn":1,"usage":{"prompt_tokens":100,"completion_tokens":25,"cached_tokens":40,"cost":0.0012}}`,
		`{"time":"` + t0.Add(250*time.Millisecond).Format(time.RFC3339Nano) + `","kind":"turn_end","turn":1}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestTimemapCmdValidationAndRun(t *testing.T) {
	if err := timemapCmd([]string{"a", "b"}); err == nil {
		t.Fatal("expected error for extra positional args")
	}
	if err := timemapCmd([]string{"-days", "-1"}); err == nil {
		t.Fatal("expected error for negative -days")
	}

	dir := t.TempDir()
	traceDir := filepath.Join(dir, "traces")
	if err := os.MkdirAll(traceDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeSampleTrace(t, filepath.Join(traceDir, "run1.jsonl"))

	outHTML := filepath.Join(dir, "out.html")
	if err := timemapCmd([]string{"-days", "0", "-no-open", "-o", outHTML, traceDir}); err != nil {
		t.Fatalf("timemapCmd HTML failed: %v", err)
	}
	htmlBytes, err := os.ReadFile(outHTML)
	if err != nil {
		t.Fatalf("read generated HTML: %v", err)
	}
	if !strings.Contains(string(htmlBytes), "test-model") {
		t.Fatalf("generated HTML missing trace model data")
	}

	if err := timemapCmd([]string{"-days", "0", "-json", traceDir}); err != nil {
		t.Fatalf("timemapCmd -json failed: %v", err)
	}
}

func TestCostmapCmdAndStatsCmd(t *testing.T) {
	if err := costmapCmd([]string{"a", "b"}); err == nil {
		t.Fatal("expected usage error for costmapCmd >1 args")
	}
	if err := statsCmd([]string{"a", "b"}); err == nil {
		t.Fatal("expected usage error for statsCmd >1 args")
	}

	tracePath := filepath.Join(t.TempDir(), "trace.jsonl")
	writeSampleTrace(t, tracePath)

	if err := costmapCmd([]string{tracePath}); err != nil {
		t.Fatalf("costmapCmd plain failed: %v", err)
	}
	if err := costmapCmd([]string{"-json", tracePath}); err != nil {
		t.Fatalf("costmapCmd -json failed: %v", err)
	}
	if err := statsCmd([]string{tracePath}); err != nil {
		t.Fatalf("statsCmd plain failed: %v", err)
	}
	if err := statsCmd([]string{"-json", tracePath}); err != nil {
		t.Fatalf("statsCmd -json failed: %v", err)
	}
}
