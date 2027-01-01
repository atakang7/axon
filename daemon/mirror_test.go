package daemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/daemon/client"
	"github.com/atakang7/axon/v2/daemon/mirror"
)

// A command on another machine sees the project's files, and what it writes
// or removes comes back; per-machine folders stay where they are.
func TestEnvExecSharesProjectFolder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	d := &Daemon{Name: "box"}
	srv := httptest.NewServer(d.Handler())
	defer srv.Close()
	local := t.TempDir()
	os.WriteFile(filepath.Join(local, "in.txt"), []byte("from here"), 0o644)
	os.WriteFile(filepath.Join(local, "old.txt"), []byte("x"), 0o644)
	os.MkdirAll(filepath.Join(local, "node_modules", "m"), 0o755)
	os.WriteFile(filepath.Join(local, "node_modules", "m", "a.js"), []byte("skip"), 0o644)
	e := &client.Envs{Addrs: []string{strings.TrimPrefix(srv.URL, "http://")}, Local: local}

	cmd := "cat in.txt && echo made > out.txt && rm old.txt"
	if runtime.GOOS == "windows" {
		cmd = "Get-Content in.txt; Set-Content -NoNewline -Path out.txt -Value made; Remove-Item old.txt"
	}
	out, code, err := e.Exec(context.Background(), "box", cmd, "", 30)
	if err != nil || code != 0 || !strings.Contains(out, "from here") {
		t.Fatalf("exec: %q %d %v", out, code, err)
	}
	if got, _ := os.ReadFile(filepath.Join(local, "out.txt")); !strings.HasPrefix(string(got), "made") {
		ents, _ := os.ReadDir(local)
		r, _ := mirror.Root(mirror.WorkspaceID(local))
		rents, _ := os.ReadDir(r)
		t.Fatalf("out.txt not back: %q out=%q local=%v remote=%v", got, out, ents, rents)
	}
	if _, err := os.Stat(filepath.Join(local, "old.txt")); !os.IsNotExist(err) {
		t.Fatal("old.txt should be gone")
	}
	root, _ := mirror.Root(mirror.WorkspaceID(local))
	if _, err := os.Stat(filepath.Join(root, "node_modules")); !os.IsNotExist(err) {
		t.Fatal("node_modules copied")
	}
	// A second command sends nothing new and still sees the file.
	if out, _, _ := e.Exec(context.Background(), "box", "cat out.txt", "", 30); !strings.Contains(out, "made") {
		t.Fatalf("second exec: %q", out)
	}
	if _, err := mirror.SafeJoin(root, "../evil"); err == nil {
		t.Fatal("escape allowed")
	}
}

// shell picks the command for this machine's shell.
func shell(unix, windows string) string {
	if runtime.GOOS == "windows" {
		return windows
	}
	return unix
}

// mirrorBox is a machine that shares a new project folder with this one. hook,
// when set, runs between the copy out and the command.
func mirrorBox(t *testing.T, hook func(root string)) (e *client.Envs, local string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	local = t.TempDir()
	root, err := mirror.Root(mirror.WorkspaceID(local))
	if err != nil {
		t.Fatal(err)
	}
	h := (&Daemon{Name: "box"}).Handler()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/exec" && hook != nil {
			hook(root)
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return &client.Envs{Addrs: []string{strings.TrimPrefix(srv.URL, "http://")}, Local: local}, local
}

func put(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func wantFile(t *testing.T, dir, name, body string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil || strings.TrimSpace(string(got)) != body {
		t.Errorf("%s = %q, %v; want %q", name, got, err, body)
	}
}

// An edit made here while a remote command runs is newer than the copy that
// command worked on, so neither its version nor its deletion may win.
func TestLocalEditsDuringARemoteCommandAreKept(t *testing.T) {
	var here string
	e, local := mirrorBox(t, func(string) {
		put(t, here, "changed.txt", "edit")
		put(t, here, "removed.txt", "edit")
		put(t, here, "new.txt", "edit")
	})
	here = local
	put(t, local, "changed.txt", "base")
	put(t, local, "removed.txt", "base")
	put(t, local, "quiet.txt", "base")
	out, _, err := e.Exec(context.Background(), "box", shell(
		"echo remote > changed.txt; echo remote > new.txt; echo remote > quiet.txt; rm removed.txt",
		"'remote' > changed.txt; 'remote' > new.txt; Set-Content quiet.txt remote; Remove-Item removed.txt"), "", 30)
	if err != nil {
		t.Fatal(err)
	}
	wantFile(t, local, "changed.txt", "edit")
	wantFile(t, local, "removed.txt", "edit")
	wantFile(t, local, "new.txt", "edit")
	wantFile(t, local, "quiet.txt", "remote")
	if !strings.Contains(out, "changed.txt, new.txt, removed.txt") {
		t.Errorf("the kept files are not named: %q", out)
	}
}

// A file that grew past the copy limit still exists on the other machine.
func TestAFileTooLargeToCopyBackIsNotDeletedHere(t *testing.T) {
	e, local := mirrorBox(t, func(root string) {
		if err := os.Truncate(filepath.Join(root, "data.bin"), mirror.MaxFile+1); err != nil {
			t.Error(err)
		}
	})
	put(t, local, "data.bin", "small")
	out, _, err := e.Exec(context.Background(), "box", "echo hi", "", 30)
	if err != nil {
		t.Fatal(err)
	}
	wantFile(t, local, "data.bin", "small")
	if !strings.Contains(out, "data.bin") {
		t.Errorf("the file left behind is not named: %q", out)
	}
}

// A copy that vanished (a cleaned home folder, a reinstalled machine) is not a
// command deleting the project.
func TestAVanishedCopyDeletesNothingHere(t *testing.T) {
	for name, wreck := range map[string]func(string) error{
		"empty": func(root string) error { return os.Remove(filepath.Join(root, "a.txt")) },
		"gone":  os.RemoveAll,
	} {
		t.Run(name, func(t *testing.T) {
			e, local := mirrorBox(t, func(root string) {
				if err := wreck(root); err != nil {
					t.Error(err)
				}
			})
			put(t, local, "a.txt", "keep")
			out, _, err := e.Exec(context.Background(), "box", "echo hi", "", 30)
			if err != nil {
				t.Fatal(err)
			}
			wantFile(t, local, "a.txt", "keep")
			if !strings.Contains(out, "nothing was removed here") {
				t.Errorf("not reported: %q", out)
			}
		})
	}
}
