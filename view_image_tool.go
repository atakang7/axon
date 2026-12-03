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
	return Tool{Name: "view_image", Description: "Look at a local image file (png, jpg, webp, gif) with your own vision. The image is shown to you right after this call. Use it to see downloaded images, screenshots and photos instead of asking others to describe them.", Schema: obj("object", props{
		"path": strSchema("Image file path, absolute or relative to the workspace"),
	}, []string{"path"}), Fn: func(ctx context.Context, raw json.RawMessage) (string, error) {
		var a struct{ Path string }
		if err := json.Unmarshal(raw, &a); err != nil {
			return "", err
		}
		p := a.Path
		if !filepath.IsAbs(p) {
			p = filepath.Join(ws.Dir(), p)
		}
		st, err := os.Stat(p)
		if err != nil {
			return "", fmt.Errorf("view_image: %v", err)
		}
		if st.IsDir() {
			return "", fmt.Errorf("view_image: %s is a folder", p)
		}
		if st.Size() > maxImageBytes {
			return "", fmt.Errorf("view_image: %s is %d bytes, over the %d byte limit", p, st.Size(), maxImageBytes)
		}
		return imageResultPrefix + p + "\nImage " + filepath.Base(p) + " is shown to you in the next message.", nil
	}}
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
