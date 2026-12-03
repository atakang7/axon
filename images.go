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
	return withImagePartsForModel(messages, false)
}

// withImagePartsForModel also shows the images from the latest tool results
// (screenshots, view_image) when vision says the model accepts images.
func withImagePartsForModel(messages any, vision bool) any {
	raw, err := json.Marshal(messages)
	if err != nil {
		return messages
	}
	rawStr := string(raw)
	hasUserImages := strings.Contains(rawStr, `"images":`)
	hasToolShot := vision && (strings.Contains(rawStr, "[screenshot saved to ") || strings.Contains(rawStr, imageAttachedPrefix))
	if !hasUserImages && !hasToolShot {
		return messages
	}
	var out []map[string]any
	if json.Unmarshal(raw, &out) != nil {
		return messages
	}
	if hasUserImages {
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
	}
	// If the latest turn step just captured a browser screenshot and the model
	// supports vision, project the live frame as a trailing visual part so the
	// model sees the rendered page without mutating the saved session log.
	if hasToolShot && len(out) > 0 {
		// Every image in the latest run of tool results (view_image calls made
		// together, or a screenshot), oldest first.
		var shots []string
		for i := len(out) - 1; i >= 0; i-- {
			role, _ := out[i]["role"].(string)
			if role != "tool" {
				break
			}
			c, _ := out[i]["content"].(string)
			if p := extractSavedScreenshot(c); p != "" {
				shots = append([]string{p}, shots...)
			}
		}
		if len(shots) > 0 {
			parts := []any{map[string]any{"type": "text", "text": "[images from your last tool calls (view_image or take_screenshot), in call order: inspect visually and continue]"}}
			for _, p := range shots {
				parts = append(parts, imagePart(p))
			}
			out = append(out, map[string]any{"role": "user", "content": parts})
		}
	}
	return out
}

func extractSavedScreenshot(s string) string {
	prefix := "[screenshot saved to "
	idx := strings.LastIndex(s, prefix)
	if j := strings.LastIndex(s, imageAttachedPrefix); j > idx {
		prefix, idx = imageAttachedPrefix, j
	}
	if idx < 0 {
		return ""
	}
	rest := s[idx+len(prefix):]
	end := strings.IndexByte(rest, ']')
	if end <= 0 {
		return ""
	}
	return strings.TrimSpace(rest[:end])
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
