package bridge

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Turn is what the model is asked: images go with the words, files are named
// after them by absolute path for the model to read with its tools.
type Turn struct {
	Text   string
	Images []string
}

func turnOf(r Request) (Turn, error) {
	if r.Text == "" && len(r.Images) == 0 && len(r.Files) == 0 {
		return Turn{}, errors.New("A prompt is required")
	}
	t := Turn{Text: strings.TrimSpace(r.Text)}
	for _, p := range r.Images {
		abs, _ := filepath.Abs(p) // on failure abs is "" and Stat reports it
		if fi, err := os.Stat(abs); err != nil || fi.IsDir() {
			return Turn{}, fmt.Errorf("Attached image %s cannot be read", p)
		}
		t.Images = append(t.Images, abs)
	}
	if len(r.Files) > 0 {
		var b strings.Builder
		if t.Text != "" {
			b.WriteString(t.Text + "\n\n")
		}
		b.WriteString("Attached files:")
		for _, p := range r.Files {
			abs, _ := filepath.Abs(p)
			if _, err := os.Stat(abs); err != nil {
				return Turn{}, fmt.Errorf("Attached file %s cannot be read", p)
			}
			b.WriteString("\n- " + abs)
		}
		t.Text = b.String()
	}
	if t.Text == "" && len(t.Images) > 0 {
		t.Text = "Inspect the attached image."
	}
	return t, nil
}
