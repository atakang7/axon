package axon

import (
	"context"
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
	if got := withImageParts(msgs); got == nil {
		t.Fatal("nil")
	} else if _, ok := got.([]Msg); !ok {
		t.Fatalf("messages without images were rewritten: %T", got)
	}
}

// StepWithImages records the paths on the user message and the model receives
// them in its request.
func TestStepWithImagesRecordsPaths(t *testing.T) {
	cfg := noToolsConfig(t)
	model := newQueueModel(scriptedReply{msg: finalMsg("a cat")})
	cfg.Model = model
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, err := a.StepWithImages(context.Background(), "look", []string{"/tmp/cat.jpg"}); err != nil {
		t.Fatal(err)
	}
	var user *Msg
	for i := range a.session.Messages {
		if a.session.Messages[i].Role == "user" {
			user = &a.session.Messages[i]
		}
	}
	if user == nil || len(user.Images) != 1 || user.Images[0] != "/tmp/cat.jpg" {
		t.Fatalf("user message = %+v", user)
	}
	data, _ := os.ReadFile(a.SessionPath())
	if !strings.Contains(string(data), `"images"`) {
		t.Fatal("the session log does not record the attachment")
	}
	reqs := model.reqs()
	found := false
	for _, m := range reqs[len(reqs)-1].Messages {
		if len(m.Images) == 1 {
			found = true
		}
	}
	if !found {
		t.Fatal("the model's request has no image")
	}
}

func TestCleanSystemEnvStripsAllCredentials(t *testing.T) {
	t.Setenv("OPENROUTER_API_KEY", "sk-or-secret")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-secret")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "oauth-secret")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "aws-secret")
	env := cleanSystemEnv()
	joined := strings.Join(env, "\n")
	for _, secret := range []string{"sk-or-secret", "sk-ant-secret", "oauth-secret", "aws-secret", "OPENROUTER_API_KEY", "ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN"} {
		if strings.Contains(joined, secret) {
			t.Fatalf("cleanSystemEnv leaked %q", secret)
		}
	}
}

func TestBrowserScreenshotProjectedOnlyForVisionModels(t *testing.T) {
	dir := t.TempDir()
	shot := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(shot, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0}, 0o644); err != nil {
		t.Fatal(err)
	}
	msgs := []map[string]any{
		{"role": "user", "content": "open site"},
		{"role": "assistant", "tool_calls": []any{map[string]any{"id": "c1"}}},
		{"role": "tool", "tool_call_id": "c1", "content": "[screenshot saved to " + shot + "]"},
	}
	// Text-only model must not receive image_url parts.
	textProj, _ := json.Marshal(withImagePartsForModel(msgs, false))
	if strings.Contains(string(textProj), "image_url") {
		t.Fatalf("text-only model received image_url: %s", textProj)
	}
	// Vision model receives the live browser screenshot frame.
	visProj, _ := json.Marshal(withImagePartsForModel(msgs, true))
	if !strings.Contains(string(visProj), "data:image/png;base64,") {
		t.Fatalf("vision model did not receive screenshot image_url: %s", visProj)
	}
}
