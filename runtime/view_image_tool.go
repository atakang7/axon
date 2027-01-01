package axon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// imageResultPrefix marks a tool result that carries an image. execTool
// strips the line and moves the path to Msg.Images, and the request builder
// sends the pixels right after the tool results (withImageParts).
const imageResultPrefix = "\x00image:"

// screenshotSavedPrefix marks a browser screenshot the MCP client saved.
const screenshotSavedPrefix = "[screenshot saved to "

// liveToolImages is how many of the newest viewed images are sent as pixels;
// older ones become a one-line note, so a long session does not resend every
// photo on every request.
const liveToolImages = 8

// ViewImageTool lets the model look at local image file(s) itself. The model
// reads images natively; this tool only gets the pixels into the request.
func ViewImageTool(ws Workspace) Tool {
	return Tool{Name: "view_image", Description: "view_image(path | paths) → you see up to 8 images in one call", Schema: obj("object", props{
		"path":  strSchema("Single image file path, absolute or relative to the workspace"),
		"paths": map[string]any{"type": "array", "items": strSchema("Image file path"), "description": "Multiple image file paths to view together in one turn (up to 8)"},
	}, nil), Fn: func(ctx context.Context, raw json.RawMessage) (string, error) {
		var a struct {
			Path  string   `json:"path"`
			Paths []string `json:"paths"`
		}
		if err := json.Unmarshal(raw, &a); err != nil {
			return "", err
		}
		var list []string
		if strings.TrimSpace(a.Path) != "" {
			list = append(list, a.Path)
		}
		for _, p := range a.Paths {
			if strings.TrimSpace(p) != "" {
				list = append(list, p)
			}
		}
		if len(list) == 0 {
			return "", fmt.Errorf("view_image: path or paths is required")
		}
		if len(list) > liveToolImages {
			return "", fmt.Errorf("view_image: at most %d images per call (got %d)", liveToolImages, len(list))
		}
		var resolved []string
		var names []string
		for _, p := range list {
			if !filepath.IsAbs(p) {
				p = filepath.Join(ws.Dir(), p)
			}
			if err := allowPath(ws, p, false); err != nil {
				return "", fmt.Errorf("view_image: %w", err)
			}
			st, err := os.Stat(p)
			if err != nil {
				return "", fmt.Errorf("view_image: %s does not exist", p)
			}
			if st.IsDir() {
				return "", fmt.Errorf("view_image: %s is a folder", p)
			}
			if st.Size() > maxImageBytes {
				return "", fmt.Errorf("view_image: %s is %d bytes, over the %d byte limit", p, st.Size(), maxImageBytes)
			}
			// A file that is not really an image would make the provider reject
			// the whole request, so only known image signatures pass.
			head := make([]byte, 16)
			if f, err := os.Open(p); err == nil {
				n, _ := f.Read(head)
				head = head[:n]
				f.Close()
			}
			if !isImageData(head) {
				return "", fmt.Errorf("view_image: %s is not a png, jpg, webp or gif image (by its content)", p)
			}
			resolved = append(resolved, p)
			names = append(names, filepath.Base(p))
		}
		var b strings.Builder
		for _, p := range resolved {
			b.WriteString(imageResultPrefix)
			b.WriteString(p)
			b.WriteByte('\n')
		}
		if len(names) == 1 {
			b.WriteString("Image " + names[0] + " is shown to you in the next message.")
		} else {
			b.WriteString("Images " + strings.Join(names, ", ") + " are shown to you in the next message.")
		}
		return b.String(), nil
	}}
}

// isImageData reports whether a file's first bytes are a PNG, JPEG, GIF or
// WebP signature.
func isImageData(b []byte) bool {
	s := string(b)
	return strings.HasPrefix(s, "\x89PNG\r\n\x1a\n") ||
		strings.HasPrefix(s, "\xff\xd8\xff") ||
		strings.HasPrefix(s, "GIF87a") || strings.HasPrefix(s, "GIF89a") ||
		(len(s) >= 12 && s[:4] == "RIFF" && s[8:12] == "WEBP")
}

// splitImageResult takes the image path out of a tool result.
//
// A browser screenshot (an MCP image result, saved by the client as
// "[screenshot saved to PATH]") is attached the same way, text kept.
func splitImageResult(out string) (string, []string) {
	if !strings.HasPrefix(out, imageResultPrefix) {
		var shots []string
		rest := out
		for {
			i := strings.Index(rest, screenshotSavedPrefix)
			if i < 0 {
				break
			}
			rest = rest[i+len(screenshotSavedPrefix):]
			end := strings.IndexByte(rest, ']')
			if end <= 0 {
				break
			}
			shots = append(shots, strings.TrimSpace(rest[:end]))
		}
		return out, shots
	}
	var paths []string
	rest := out
	for strings.HasPrefix(rest, imageResultPrefix) {
		rest = strings.TrimPrefix(rest, imageResultPrefix)
		path, next, _ := strings.Cut(rest, "\n")
		paths = append(paths, path)
		rest = next
	}
	return rest, paths
}
