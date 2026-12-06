package axon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestViewImageSendsPixelsAfterToolRun(t *testing.T) {
	dir := t.TempDir()
	img := filepath.Join(dir, "a.jpg")
	os.WriteFile(img, []byte{0xFF, 0xD8, 0xFF, 0x00}, 0o644)
	out, err := ViewImageTool(dirWS(dir)).Fn(nil, json.RawMessage(`{"path":"a.jpg"}`))
	if err != nil {
		t.Fatal(err)
	}
	text, images := splitImageResult(out)
	if len(images) != 1 || images[0] != img || strings.Contains(text, "\x00") {
		t.Fatalf("split: %q %v", text, images)
	}
	msgs := []Msg{
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "1"}, {ID: "2"}}},
		{Role: "tool", ToolCallID: "1", Content: text, Images: images},
		{Role: "tool", ToolCallID: "2", Content: "ok"},
	}
	raw, _ := json.Marshal(withImageParts(msgs, true))
	var got []map[string]any
	json.Unmarshal(raw, &got)
	if len(got) != 4 || got[1]["role"] != "tool" || got[2]["role"] != "tool" || got[3]["role"] != "user" {
		t.Fatalf("order: %s", raw)
	}
	if !strings.Contains(string(raw), "data:image/jpeg;base64,") {
		t.Fatalf("no pixels: %s", raw)
	}
}

func TestViewImageDropsPixelsAfterAssistantReplied(t *testing.T) {
	dir := t.TempDir()
	img := filepath.Join(dir, "old.jpg")
	os.WriteFile(img, []byte{0xFF, 0xD8, 0xFF, 0x00}, 0o644)
	msgs := []Msg{
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "1"}}},
		{Role: "tool", ToolCallID: "1", Content: "ok", Images: []string{img}},
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "2"}}},
		{Role: "tool", ToolCallID: "2", Content: "edited"},
	}
	raw, _ := json.Marshal(withImageParts(msgs, true))
	if strings.Contains(string(raw), "data:image/jpeg;base64,") {
		t.Fatalf("stale image pixels were resent after assistant already replied: %s", raw)
	}
	if !strings.Contains(string(raw), "old.jpg") {
		t.Fatalf("expected note referencing old.jpg: %s", raw)
	}
}
