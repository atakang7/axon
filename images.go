package axon

import (
	"encoding/base64"
	"encoding/json"
	"mime"
	"os"
	"path/filepath"
	"strings"
)

// maxImageBytes bounds one attached image; a larger file is named in the
// request instead of sent, so one photo cannot exhaust the request size.
const maxImageBytes = 8 << 20

// withImageParts turns the user messages that carry images into the
// OpenAI-style content parts providers read: the text, then one image_url
// part per file as a data URL. Messages without images pass through as they
// are, so a conversation without attachments sends exactly what it did.
// The files are read at request time: the log keeps only their paths.
func withImageParts(messages any) any {
	raw, err := json.Marshal(messages)
	if err != nil || !strings.Contains(string(raw), `"images":`) {
		return messages
	}
	var out []map[string]any
	if json.Unmarshal(raw, &out) != nil {
		return messages
	}
	for _, m := range out {
		list, ok := m["images"].([]any)
		delete(m, "images")
		if !ok || len(list) == 0 {
			continue
		}
		var parts []any
		switch c := m["content"].(type) {
		case string:
			if c != "" {
				parts = append(parts, map[string]any{"type": "text", "text": c})
			}
		case []any:
			parts = append(parts, c...)
		}
		for _, p := range list {
			path, _ := p.(string)
			parts = append(parts, imagePart(path))
		}
		m["content"] = parts
	}
	return out
}

// imagePart is the content part for one image file, or a text part saying
// why it could not be sent.
func imagePart(path string) map[string]any {
	data, err := os.ReadFile(path)
	switch {
	case err != nil:
		return map[string]any{"type": "text", "text": "[attached image " + path + " could not be read]"}
	case len(data) > maxImageBytes:
		return map[string]any{"type": "text", "text": "[attached image " + path + " is too large to send]"}
	}
	return map[string]any{"type": "image_url", "image_url": map[string]any{
		"url": "data:" + imageMIME(path, data) + ";base64," + base64.StdEncoding.EncodeToString(data),
	}}
}

func imageMIME(path string, data []byte) string {
	if t := mime.TypeByExtension(strings.ToLower(filepath.Ext(path))); strings.HasPrefix(t, "image/") {
		return t
	}
	switch {
	case len(data) > 3 && data[0] == 0xFF && data[1] == 0xD8:
		return "image/jpeg"
	case len(data) > 8 && string(data[1:4]) == "PNG":
		return "image/png"
	case len(data) > 12 && string(data[8:12]) == "WEBP":
		return "image/webp"
	case len(data) > 3 && string(data[:3]) == "GIF":
		return "image/gif"
	}
	return "image/png"
}
