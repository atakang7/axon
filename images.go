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
//
// Tool-result images (view_image, browser screenshots) are sent only when
// vision says the model accepts images; a text-only model gets a note.
func withImageParts(messages any, vision bool) any {
	raw, err := json.Marshal(messages)
	if err != nil || !strings.Contains(string(raw), `"images":`) {
		return messages
	}
	var out []map[string]any
	if json.Unmarshal(raw, &out) != nil {
		return messages
	}
	if !vision {
		for _, m := range out {
			if m["role"] == "tool" {
				if _, ok := m["images"]; ok {
					delete(m, "images")
					c, _ := m["content"].(string)
					m["content"] = c + " [image not shown: this model has no image input]"
				}
			}
		}
	}
	out = withToolImages(out)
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

// withToolImages moves the images of tool results (view_image, screenshot) into
// one user message after each run of tool results: tool messages carry text only
// for most providers, and a user message may not sit between the results of one
// assistant turn. Only tool-result images from the current (unseen) tool run —
// after the last assistant message — are sent as live pixels; once the assistant
// has already seen an image and replied, re-uploading/re-encoding the full PNG
// on every subsequent turn destroys TTFT and prompt caching.
func withToolImages(msgs []map[string]any) []map[string]any {
	lastAssistant := -1
	for i, m := range msgs {
		if m["role"] == "assistant" {
			lastAssistant = i
		}
	}
	unseenTotal := 0
	anyImages := false
	for i, m := range msgs {
		if m["role"] == "tool" {
			if l, ok := m["images"].([]any); ok && len(l) > 0 {
				anyImages = true
				if i > lastAssistant {
					unseenTotal += len(l)
				}
			}
		}
	}
	if !anyImages {
		return msgs
	}
	unseenSeen := 0
	var out []map[string]any
	var pending []any
	var notes []string
	flush := func() {
		if len(pending) == 0 && len(notes) == 0 {
			return
		}
		var text string
		if len(pending) > 0 {
			text = "Images from tool result, shown to you directly."
			if len(notes) > 0 {
				text += " Earlier images no longer attached: " + strings.Join(notes, ", ") + "."
			}
		} else {
			text = "Earlier viewed image(s) no longer attached: " + strings.Join(notes, ", ") + " (call view_image to see again)."
		}
		m := map[string]any{"role": "user", "content": text}
		if len(pending) > 0 {
			m["images"] = pending
		}
		out = append(out, m)
		pending, notes = nil, nil
	}
	for i, m := range msgs {
		if m["role"] != "tool" {
			flush()
			out = append(out, m)
			continue
		}
		if l, ok := m["images"].([]any); ok {
			delete(m, "images")
			for _, p := range l {
				if i > lastAssistant {
					unseenSeen++
					if unseenTotal-unseenSeen < liveToolImages {
						pending = append(pending, p)
						continue
					}
				}
				if s, _ := p.(string); s != "" {
					notes = append(notes, filepath.Base(s))
				}
			}
		}
		out = append(out, m)
	}
	flush()
	return out
}
