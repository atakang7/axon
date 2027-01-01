package runner

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/atakang7/axon/v2/acp/home"
)

func TestAWorkerAlwaysGetsAFullPath(t *testing.T) {
	base := t.TempDir()
	for _, d := range []string{"shop", filepath.Join("projects", "blog")} {
		if err := os.MkdirAll(filepath.Join(base, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(base) // a project next to the working directory was once kept relative
	for _, c := range []struct {
		spec home.SpawnSpec
		want string
	}{
		{home.SpawnSpec{Project: "shop"}, filepath.Join(base, "shop")},
		{home.SpawnSpec{Project: "blog"}, filepath.Join(base, "projects", "blog")},
		{home.SpawnSpec{Cwd: "shop", Project: "blog"}, filepath.Join(base, "shop")},
		{home.SpawnSpec{Cwd: filepath.Join(base, "shop")}, filepath.Join(base, "shop")},
		{home.SpawnSpec{Cwd: "gone", Project: "gone"}, base},
	} {
		if got := WorkDir(base, c.spec); got != c.want {
			t.Errorf("WorkDir(%+v) = %q, want %q", c.spec, got, c.want)
		}
	}
	if got := WorkDir("", home.SpawnSpec{Project: "shop"}); !filepath.IsAbs(got) {
		t.Errorf("without a base folder: %q is not a full path", got)
	}
}
