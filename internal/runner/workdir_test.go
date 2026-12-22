package runner

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/atakang7/axon/v2/internal/control"
)

func TestAWorkerAlwaysGetsAFullPath(t *testing.T) {
	base := t.TempDir()
	for _, d := range []string{"shop", filepath.Join("projects", "blog")} {
		if err := os.MkdirAll(filepath.Join(base, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", base)
	t.Setenv("USERPROFILE", base)
	t.Chdir(base) // a project next to the working directory was once kept relative
	for _, c := range []struct {
		spec control.SpawnSpec
		want string
	}{
		{control.SpawnSpec{Project: "shop"}, filepath.Join(base, "shop")},
		{control.SpawnSpec{Project: "blog"}, filepath.Join(base, "projects", "blog")},
		{control.SpawnSpec{Cwd: "shop", Project: "blog"}, filepath.Join(base, "shop")},
		{control.SpawnSpec{Cwd: filepath.Join(base, "shop")}, filepath.Join(base, "shop")},
		{control.SpawnSpec{Cwd: "~/projects/blog"}, filepath.Join(base, "projects", "blog")},
		{control.SpawnSpec{Cwd: "~"}, base},
		{control.SpawnSpec{}, base},
	} {
		if got, err := WorkDir(base, c.spec); err != nil || got != c.want {
			t.Errorf("WorkDir(%+v) = %q, %v, want %q", c.spec, got, err, c.want)
		}
	}
	for _, gone := range []control.SpawnSpec{{Project: "gone"}, {Cwd: filepath.Join(base, "gone")}} {
		if got, err := WorkDir(base, gone); !errors.Is(err, control.ErrNoFolder) {
			t.Errorf("WorkDir(%+v) = %q, %v: work went to a folder nobody named", gone, got, err)
		}
	}
	if got, _ := WorkDir("", control.SpawnSpec{Project: "shop"}); !filepath.IsAbs(got) {
		t.Errorf("without a base folder: %q is not a full path", got)
	}
}
