package axon

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/env"
)

// keepsFolder is a machine whose new daemon has folder as the shared one.
func keepsFolder(t *testing.T, name, id, folder string) *EnvDaemon {
	t.Helper()
	dir := t.TempDir()
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(filepath.Join(folder, ".axon-share"), []byte(id), 0o644))
	quoted := strings.ReplaceAll(folder, `\`, `\\`)
	must(os.WriteFile(filepath.Join(dir, "share.json"),
		[]byte(`{"id":"`+id+`","name":"axon","user":"u","password":"p","folder":"`+quoted+`"}`), 0o600))
	house := &env.Daemon{Name: name, Dir: dir, Net: &env.Tailnet{}}
	must(house.Open(context.Background()))
	return &EnvDaemon{Name: name, House: house}
}

func TestACommandRunsInTheSharedFolderWithoutCopying(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	// One folder under two paths, as two machines see it.
	folder := t.TempDir()
	project := filepath.Join(folder, "shop")
	if err := os.MkdirAll(filepath.Join(project, "node_modules"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(project, "in.txt"), []byte("same file"), 0o644)
	os.Mkdir(filepath.Join(project, "sub"), 0o755)

	here := httptest.NewServer(keepsFolder(t, "lab", "one", folder).Handler())
	defer here.Close()
	t.Setenv("AXON_ENV_LISTEN", strings.TrimPrefix(here.URL, "http://"))
	pc := keepsFolder(t, "pc", "one", folder)
	there := httptest.NewServer(pc.Handler())
	defer there.Close()

	e := &Envs{Addrs: []string{strings.TrimPrefix(there.URL, "http://")}, Local: project}
	ctx := context.Background()
	read, where := "cat in.txt", "pwd"
	if runtime.GOOS == "windows" {
		read, where = "Get-Content in.txt", "(Get-Location).Path"
	}
	if out, code, err := e.Exec(ctx, "pc", read, "", 30); err != nil || code != 0 || !strings.Contains(out, "same file") {
		t.Fatalf("exec: %q %d %v", out, code, err)
	}
	// A folder of the project written as a path of this machine.
	if out, _, err := e.Exec(ctx, "pc", where, filepath.Join(project, "sub"), 30); err != nil || !strings.HasSuffix(strings.TrimSpace(out), "sub") {
		t.Fatalf("sub folder: %q %v", out, err)
	}
	if _, err := os.Stat(filepath.Join(home, ".axon", "mirror")); !os.IsNotExist(err) {
		t.Fatal("the project was copied")
	}

	// The other machine lost the folder: refused, never copied.
	os.Remove(filepath.Join(folder, ".axon-share"))
	if _, _, err := e.Exec(ctx, "pc", read, "", 30); err == nil || !strings.Contains(err.Error(), "shared folder") {
		t.Fatalf("lost folder: %v", err)
	}
	pc.House = nil
	e.found = nil
	if _, _, err := e.Exec(ctx, "pc", read, "", 30); err == nil || !strings.Contains(err.Error(), "not open on pc") {
		t.Fatalf("no shared folder there: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".axon", "mirror")); !os.IsNotExist(err) {
		t.Fatal("the project was copied after all")
	}
}

func TestProjectOutsideTheSharedFolderIsCopied(t *testing.T) {
	folder := t.TempDir()
	here := httptest.NewServer(keepsFolder(t, "lab", "one", folder).Handler())
	defer here.Close()
	t.Setenv("AXON_ENV_LISTEN", strings.TrimPrefix(here.URL, "http://"))
	if at := (&Envs{Local: t.TempDir()}).place(context.Background()); at != nil {
		t.Fatalf("place %+v", at)
	}
	if at := (&Envs{Local: folder}).place(context.Background()); at == nil || at.Path != "." {
		t.Fatalf("the folder itself: %+v", at)
	}
}
