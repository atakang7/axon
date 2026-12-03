package axon

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestShowOptionsRendersDiagramsAndImages(t *testing.T) {
	ws := optWS{t.TempDir()}
	img := ws.Dir() + "/ref.png"
	os.WriteFile(img, []byte{0x89, 'P', 'N', 'G'}, 0o644)
	raw, _ := json.Marshal(map[string]any{"goal": "hero", "question": "Which?", "options": []map[string]any{
		{"title": "Flow", "why": "w", "preview": "flowchart LR\n A-->B", "recommended": true},
		{"title": "Ref", "why": "w", "preview": img},
		{"title": "Text", "why": "w", "preview": "a few lines"},
	}})
	out, err := ShowOptionsTool(ws).Fn(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	page := strings.TrimSpace(out[strings.Index(out, "Previews: ")+10 : strings.Index(out, "\n\nShown")])
	b, _ := os.ReadFile(page)
	for _, want := range []string{"class=mermaid", "<img src=", "<pre>a few lines</pre>", "mermaid@11.4.1"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("page missing %q", want)
		}
	}
}
