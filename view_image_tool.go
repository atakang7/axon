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
const liveToolImages = 2

// ViewImageTool lets the model look at a local image file itself. The model
// reads images natively; this tool only gets the pixels into the request.
func ViewImageTool(ws Workspace) Tool {
	return Tool{Name: "view_image", Description: "Look at a local user image file (png, jpg, webp, gif) with your own vision (photos/downloads ONLY). In mentor mode (when council/brother are present), do NOT call view_image on your own screenshots, Blender renders, frames, or thumbnails — pass those PNG paths directly to council and brother in artifacts.", Schema: obj("object", props{
		"path": strSchema("Image file path, absolute or relative to the workspace"),
	}, []string{"path"}), Fn: func(ctx context.Context, raw json.RawMessage) (string, error) {
		var a struct{ Path string }
		if err := json.Unmarshal(raw, &a); err != nil {
			return "", err
		}
		p := a.Path
		if strings.TrimSpace(p) == "" {
			return "", fmt.Errorf("view_image: path is required")
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(ws.Dir(), p)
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
		return imageResultPrefix + p + "\nImage " + filepath.Base(p) + " is shown to you in the next message.", nil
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
	rest := strings.TrimPrefix(out, imageResultPrefix)
	path, text, _ := strings.Cut(rest, "\n")
	return text, []string{path}
}
