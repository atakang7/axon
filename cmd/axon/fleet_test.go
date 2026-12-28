package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/atakang7/axon/v2/internal/control"
)

func TestAProjectIsFoundByName(t *testing.T) {
	folder, house := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(folder, "own"), 0o755); err != nil {
		t.Fatal(err)
	}
	place := projectPlace(folder, func(name string) (string, error) {
		if name == "shop" {
			return filepath.Join(house, "shop"), nil
		}
		return "", errors.New("the shared folder is not here")
	})
	if s, err := place(control.SpawnSpec{Project: "shop"}); err != nil || s.Cwd != filepath.Join(house, "shop") {
		t.Fatal(s, err)
	}
	helper := []string{"lab:w1"}
	if s, err := place(control.SpawnSpec{Project: "own", StartedBy: helper}); err != nil || s.Cwd != "" {
		t.Fatal(s, err)
	}
	if _, err := place(control.SpawnSpec{Project: "none", StartedBy: helper}); err == nil {
		t.Fatal("a helper would work in the wrong folder")
	}
	if _, err := place(control.SpawnSpec{Project: "new idea"}); err != nil {
		t.Fatal(err)
	}
}
