package axon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// imageAttachedPrefix marks a tool result that carries a local image. The
// request builder (withImagePartsForModel) sends the pixels of every image in
// the latest run of tool results to a vision model, the same way it shows
// browser screenshots.
const imageAttachedPrefix = "[image attached "

// ViewImageTool lets the model look at a local image file itself. The model
// reads images natively; this tool only gets the pixels into the request.
func ViewImageTool(ws Workspace) Tool {
	return Tool{Name: "view_image", Description: "Look at a local image file (png, jpg, webp, gif) with your own vision. The image is shown to you right after this call. Use it to see downloaded images, screenshots and photos yourself instead of asking others to describe them.", Schema: obj("object", props{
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
		return "Image " + filepath.Base(p) + " is shown to you in the next message. " + imageAttachedPrefix + p + "]", nil
	}}
}
