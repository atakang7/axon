package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atakang7/axon/v2"
	"github.com/atakang7/axon/v2/internal/config"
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

func TestEditorHistoryNilSafeAndTruncation(t *testing.T) {
	if got := todosOf(nil); len(got) != 0 {
		t.Fatalf("todosOf(nil) = %v, want empty", got)
	}
	hNil := historyOf(nil)
	if msgs, ok := hNil["messages"].([]axon.Msg); !ok || len(msgs) != 0 {
		t.Fatalf("historyOf(nil) messages = %#v, want empty", hNil["messages"])
	}

	bigToolOut := strings.Repeat("ğ", historyResultLimit) // 2-byte UTF-8 rune
	s := &axon.Session{
		Cwd:   "/work",
		Title: "demo",
		Messages: []axon.Msg{
			{Role: "system", Content: "you are an agent"},
			{Role: "system", Content: "[the edit to foo.go was reverted]"},
			{Role: "user", Content: "hi"},
			{Role: "tool", Content: bigToolOut},
		},
	}
	h := historyOf(s)
	msgs := h["messages"].([]axon.Msg)
	if len(msgs) != 3 {
		t.Fatalf("expected 3 messages (revert note + user + tool), got %d", len(msgs))
	}
	if !strings.HasSuffix(msgs[2].Content, "\n[...]") {
		t.Fatalf("expected truncated tool output to end with [...]")
	}
	if len(msgs[2].Content) > historyResultLimit+16 {
		t.Fatalf("tool output not bounded: len=%d", len(msgs[2].Content))
	}
}

func TestFavoriteModelsAndStepInput(t *testing.T) {
	catalog := []catalogModel{
		{ID: "a/1", Name: "Model A"},
		{ID: "b/2", Name: "Model B"},
	}
	favs := favoriteModels(catalog, []string{"b/2", "missing/3"})
	if len(favs) != 2 || favs[0].Name != "Model B" || favs[1].Name != "missing/3" {
		t.Fatalf("unexpected favoriteModels: %+v", favs)
	}

	dir := t.TempDir()
	img := filepath.Join(dir, "pic.png")
	txt := filepath.Join(dir, "note.txt")
	_ = os.WriteFile(img, []byte("png"), 0o644)
	_ = os.WriteFile(txt, []byte("hi"), 0o644)

	text, images, err := stepInput(editorRequest{Images: []string{img}})
	if err != nil || text != "Inspect the attached image." || len(images) != 1 {
		t.Fatalf("image-only stepInput = (%q, %v, %v)", text, images, err)
	}

	text, _, err = stepInput(editorRequest{Text: "check", Files: []string{txt}})
	if err != nil || !strings.Contains(text, "Attached files:") || !strings.Contains(text, "note.txt") {
		t.Fatalf("file stepInput = (%q, %v)", text, err)
	}

	if _, _, err := stepInput(editorRequest{Images: []string{dir}}); err == nil {
		t.Fatal("expected error when image path is a directory")
	}
}

type bridgeFakeModel struct {
	blockNext atomic.Bool
	started   chan struct{}
}

func (m *bridgeFakeModel) Complete(ctx context.Context, req Request) (*axon.Msg, error) {
	if len(req.Tools) > 0 && m.blockNext.Swap(false) { // the turn, not the naming of the session beside it
		if m.started != nil {
			close(m.started)
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if req.Stream.Token != nil {
		req.Stream.Token("hello from bridge")
	}
	return &axon.Msg{Role: "assistant", Content: "hello from bridge"}, nil
}

// Request alias helper for bridgeFakeModel signature compatibility.
type Request = axon.Request

func TestEditorBridgeEndToEndNDJSON(t *testing.T) {
	// Isolate config/session paths to temp dir so tests never touch user config.
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("APPDATA", tmp)
	t.Setenv("LOCALAPPDATA", tmp)
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()

	model := &bridgeFakeModel{started: make(chan struct{})}
	settings := axon.DefaultSettings()
	settings.Session.DataDir = filepath.Join(tmp, "data")
	settings.Providers = map[string]axon.Endpoint{
		"openrouter": {
			BaseURL: "https://openrouter.ai/api",
			Models: map[string]axon.ModelOptions{
				"demo/model": {},
			},
		},
	}
	cfg := config.Config{
		Name:         "axon",
		Provider:     "openrouter",
		ModelName:    "demo/model",
		SystemPrompt: "You are a test agent.",
		Warnings:     []string{"deprecated setting"},
	}

	done := make(chan error, 1)
	go func() {
		done <- runEditorBridgeWithIO(inR, outW, cfg, settings, model, sideModels{}, nil)
		_ = outW.Close()
	}()
	t.Cleanup(func() {
		_ = inW.Close()
		<-done
	})

	msgCh := make(chan map[string]any, 256)
	go func() {
		defer close(msgCh)
		sc := bufio.NewScanner(outR)
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for sc.Scan() {
			var m map[string]any
			if err := json.Unmarshal(sc.Bytes(), &m); err == nil {
				msgCh <- m
			}
		}
	}()
	readMsg := func() map[string]any {
		t.Helper()
		select {
		case m, ok := <-msgCh:
			if !ok {
				t.Fatalf("bridge closed unexpectedly")
			}
			return m
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for message from bridge")
			return nil
		}
	}
	send := func(line string) {
		t.Helper()
		if _, err := io.WriteString(inW, line+"\n"); err != nil {
			t.Fatalf("write to bridge: %v", err)
		}
	}
	readUntilType := func(wantType string) map[string]any {
		t.Helper()
		for {
			m := readMsg()
			if m["type"] == wantType {
				return m
			}
		}
	}

	// 1. Initial ready + warning notice (session_start event may precede ready).
	if m := readUntilType("ready"); m["state"] == nil {
		t.Fatalf("ready missing state: %v", m)
	}
	if m := readUntilType("notice"); m["text"] != "deprecated setting" {
		t.Fatalf("expected warning notice, got %v", m)
	}

	// 2. Invalid JSON produces notice.
	send("{not json")
	if m := readMsg(); m["type"] != "notice" {
		t.Fatalf("expected notice for invalid JSON, got %v", m)
	}

	// 3. Commands: get_state, context, history, set_prune_mode, set_context_limit, unknown.
	send(`{"id":"1","type":"get_state"}`)
	if m := readUntilType("response"); m["id"] != "1" || m["ok"] != true {
		t.Fatalf("get_state failed: %v", m)
	}
	send(`{"id":"2","type":"context"}`)
	if m := readUntilType("response"); m["id"] != "2" || m["ok"] != true || m["data"] == nil {
		t.Fatalf("context failed: %v", m)
	}
	send(`{"id":"3","type":"history"}`)
	if m := readUntilType("response"); m["id"] != "3" || m["ok"] != true || m["data"] == nil {
		t.Fatalf("history failed: %v", m)
	}
	send(`{"id":"4","type":"set_prune_mode","mode":"invalid"}`)
	if m := readUntilType("response"); m["id"] != "4" || m["ok"] != false {
		t.Fatalf("invalid prune mode should fail: %v", m)
	}
	send(`{"id":"5","type":"set_context_limit","tokens":-5}`)
	if m := readUntilType("response"); m["id"] != "5" || m["ok"] != false {
		t.Fatalf("negative context limit should fail: %v", m)
	}
	send(`{"id":"6","type":"set_reasoning_effort","reasoning_effort":"bogus"}`)
	if m := readUntilType("response"); m["id"] != "6" || m["ok"] != false {
		t.Fatalf("bogus reasoning effort should fail: %v", m)
	}
	send(`{"id":"7","type":"unknown_cmd"}`)
	if m := readUntilType("response"); m["id"] != "7" || m["ok"] != false {
		t.Fatalf("unknown command should fail: %v", m)
	}

	// 4. Normal step completes with turn_complete.
	send(`{"id":"8","type":"step","text":"say hello"}`)
	if m := readUntilType("response"); m["id"] != "8" || m["ok"] != true {
		t.Fatalf("step ack failed: %v", m)
	}
	if m := readUntilType("turn_complete"); m["ok"] != true || m["interrupted"] != false {
		t.Fatalf("turn_complete unexpected: %v", m)
	}

	// 5. Blocking step: concurrent command rejected while busy, cancel interrupts turn.
	model.blockNext.Store(true)
	send(`{"id":"9","type":"step","text":"slow"}`)
	if m := readUntilType("response"); m["id"] != "9" || m["ok"] != true {
		t.Fatalf("slow step ack failed: %v", m)
	}
	<-model.started
	send(`{"id":"10","type":"get_state"}`)
	if m := readUntilType("response"); m["id"] != "10" || m["ok"] != false {
		t.Fatalf("command while busy should fail: %v", m)
	}
	send(`{"id":"11","type":"cancel"}`)
	if m := readUntilType("response"); m["id"] != "11" || m["ok"] != true {
		t.Fatalf("cancel ack failed: %v", m)
	}
	if m := readUntilType("turn_complete"); m["interrupted"] != true {
		t.Fatalf("expected interrupted=true, got %v", m)
	}

	_ = inW.Close()
	for range msgCh {
	}
}
