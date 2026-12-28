package main

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/atakang7/axon/v2/internal/update"
)

// The installers and the updater must ask for the files a release has: once
// they did not, and nobody could install.
func TestTheInstallerInstallsWhatAReleaseHas(t *testing.T) {
	v1, v2 := realAxons(t)
	asset := update.Asset(runtime.GOOS, runtime.GOARCH)
	var mu sync.Mutex
	serve, damaged := v1, false
	now := func(file string, broken bool) { mu.Lock(); defer mu.Unlock(); serve, damaged = file, broken }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		file, broken := serve, damaged
		mu.Unlock()
		b, err := os.ReadFile(file)
		if err != nil {
			t.Error(err)
		}
		switch r.URL.Path {
		case "/" + asset:
			if broken {
				b = b[:len(b)/2]
			}
			_, _ = w.Write(b)
		case "/checksums.txt":
			fmt.Fprintf(w, "%064d *axon_other_amd64\n%x *%s\n", 0, sha256.Sum256(b), asset)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	home := t.TempDir()
	dir := filepath.Join(home, "my programs")
	exe := filepath.Join(dir, "axon")
	cmdline := []string{"sh", "../../scripts/install.sh"}
	if runtime.GOOS == "windows" {
		exe += ".exe"
		cmdline = []string{"powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", `..\..\scripts\install.ps1`}
	}
	// The user's own Path is changed only on a machine made for tests.
	noPath := "1"
	if os.Getenv("GITHUB_ACTIONS") == "true" {
		noPath = ""
	}
	install := func() (string, error) {
		cmd := exec.Command(cmdline[0], cmdline[1:]...)
		cmd.Env = append(os.Environ(), "HOME="+home, "SHELL=/bin/bash", "ZDOTDIR=", "AXON_DOWNLOAD="+srv.URL,
			"AXON_INSTALL_DIR="+dir, "AXON_NO_PATH="+noPath, "AXON_NO_AUTO_UPDATE=1", "NO_PROXY=127.0.0.1", "no_proxy=127.0.0.1")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	has := func(version string) {
		t.Helper()
		cmd := exec.Command(exe, "--version")
		cmd.Env = append(os.Environ(), "AXON_NO_AUTO_UPDATE=1") // or it becomes the real release
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), version) {
			t.Errorf("it is %q, %v; want %s", out, err, version)
		}
	}

	if out, err := install(); err != nil || !strings.Contains(out, "axon setup") {
		t.Fatalf("%v\n%s", err, out)
	}
	has("1.0.0")

	now(v2, true)
	if out, err := install(); err == nil || !strings.Contains(out, "damaged") {
		t.Errorf("a damaged download was taken: %v\n%s", err, out)
	}
	has("1.0.0")

	now(v2, false)
	if out, err := install(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	has("2.0.0")
	left, _ := os.ReadDir(dir)
	for _, f := range left {
		if f.Name() != filepath.Base(exe) && !strings.Contains(f.Name(), ".old.") {
			t.Errorf("left behind: %s", f.Name())
		}
	}
	if runtime.GOOS == "windows" {
		if noPath == "" {
			out, err := exec.Command("powershell", "-NoProfile", "-Command", "[Environment]::GetEnvironmentVariable('Path','User')").CombinedOutput()
			if err != nil || strings.Count(string(out), dir) != 1 {
				t.Errorf("typing axon would not start it, or it was added twice: %v %s", err, out)
			}
		}
		return
	}
	rc := ".bashrc"
	if runtime.GOOS == "darwin" {
		rc = ".bash_profile"
	}
	if b, _ := os.ReadFile(filepath.Join(home, rc)); strings.Count(string(b), dir) != 1 {
		t.Errorf("typing axon would not start it, or it was added twice: %q", b)
	}
}
