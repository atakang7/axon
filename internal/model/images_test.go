package model

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An attached image reaches the provider as an image_url part with the file's
// bytes, and the log keeps only the path.
func TestRequestBodySendsImagesAsParts(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\nfakeimage")
	path := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(path, png, 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := NewClient(ClientConfig{Provider: Provider{BaseURL: "https://x", Model: "m"}})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := c.requestBody(Request{Messages: []Msg{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "what is this?", Images: []string{path, filepath.Join(t.TempDir(), "gone.png")}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"images"`) {
		t.Fatalf("the images field leaked into the request: %s", raw)
	}
	var body struct {
		Messages []struct {
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	var parts []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		ImageURL struct {
			URL string `json:"url"`
		} `json:"image_url"`
	}
	if err := json.Unmarshal(body.Messages[1].Content, &parts); err != nil {
		t.Fatalf("user content is not parts: %s", body.Messages[1].Content)
	}
	if len(parts) != 3 || parts[0].Text != "what is this?" || parts[1].Type != "image_url" {
		t.Fatalf("parts = %+v", parts)
	}
	want := "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
	if parts[1].ImageURL.URL != want {
		t.Fatalf("image url = %q, want %q", parts[1].ImageURL.URL, want)
	}
	if parts[2].Type != "text" || !strings.Contains(parts[2].Text, "could not be read") {
		t.Fatalf("a missing file should be named, not dropped: %+v", parts[2])
	}
	if string(body.Messages[0].Content) != `"sys"` {
		t.Fatalf("a message without images changed: %s", body.Messages[0].Content)
	}
}

// Without attachments the messages are sent exactly as before.
func TestRequestBodyWithoutImagesUnchanged(t *testing.T) {
	msgs := []Msg{{Role: "user", Content: "hi"}}
	if got := withImageParts(msgs, true); got == nil {
		t.Fatal("nil")
	} else if _, ok := got.([]Msg); !ok {
		t.Fatalf("messages without images were rewritten: %T", got)
	}
}

// Pictures a tool showed come after all of that turn's results.
func TestToolPicturesFollowTheResults(t *testing.T) {
	img := filepath.Join(t.TempDir(), "a.jpg")
	os.WriteFile(img, []byte{0xFF, 0xD8, 0xFF, 0x00}, 0o644)
	msgs := []Msg{
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "1"}, {ID: "2"}}},
		{Role: "tool", ToolCallID: "1", Content: "shown", Images: []string{img}},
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

func TestViewImageKeepsNewestPixelsAfterAssistantReplied(t *testing.T) {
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
	if !strings.Contains(string(raw), "data:image/jpeg;base64,") {
		t.Fatalf("newest image was dropped after the assistant replied: %s", raw)
	}
}
