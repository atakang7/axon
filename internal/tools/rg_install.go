package tools

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

// The search tool falls back to a slow built-in walk when rg is missing (on
// Windows ~10 s per search over 2,000 files, 2026-12-11 profile). So the first
// time rg is missing, axon installs it with the system package manager in the
// background; searches use the fallback until rg is found.

var (
	rgMu        sync.Mutex
	rgResolved  string
	rgInstallMu sync.Once
	rgInstallOn = !testing.Testing() && os.Getenv("AXON_NO_RG_INSTALL") == ""
	// rgKnownPaths lists where package managers put rg when the running
	// process's PATH predates the install. Tests replace it.
	rgKnownPaths = defaultRgKnownPaths
)

// rgPath returns the rg binary to run, or "" when there is none.
func rgPath() string {
	rgMu.Lock()
	defer rgMu.Unlock()
	if rgResolved != "" {
		if _, err := os.Stat(rgResolved); err == nil {
			return rgResolved
		}
		rgResolved = ""
	}
	if p, err := exec.LookPath("rg"); err == nil {
		rgResolved = p
		return p
	}
	for _, p := range rgKnownPaths() {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			rgResolved = p
			return p
		}
	}
	return ""
}

func defaultRgKnownPaths() []string {
	if runtime.GOOS == "windows" {
		local := os.Getenv("LOCALAPPDATA")
		if local == "" {
			return nil
		}
		paths := []string{filepath.Join(local, "Microsoft", "WinGet", "Links", "rg.exe")}
		m, _ := filepath.Glob(filepath.Join(local, "Microsoft", "WinGet", "Packages", "BurntSushi.ripgrep*", "*", "rg.exe"))
		return append(paths, m...)
	}
	return []string{"/opt/homebrew/bin/rg", "/usr/local/bin/rg", "/usr/bin/rg", "/home/linuxbrew/.linuxbrew/bin/rg"}
}

// installRgInBackground starts one install attempt per process. It reports
// whether an attempt is enabled, so the fallback can say so.
func installRgInBackground() bool {
	if !rgInstallOn {
		return false
	}
	rgInstallMu.Do(func() {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			for _, c := range rgInstallCommands() {
				if _, err := exec.LookPath(c[0]); err != nil {
					continue
				}
				cmd := exec.CommandContext(ctx, c[0], c[1:]...)
				if cmd.Run() == nil && rgPath() != "" {
					return
				}
			}
		}()
	})
	return true
}

func rgInstallCommands() [][]string {
	switch runtime.GOOS {
	case "windows":
		return [][]string{
			{"winget", "install", "--id", "BurntSushi.ripgrep.MSVC", "-e", "--silent", "--disable-interactivity", "--accept-source-agreements", "--accept-package-agreements"},
			{"scoop", "install", "ripgrep"},
			{"choco", "install", "ripgrep", "-y"},
		}
	case "darwin":
		return [][]string{{"brew", "install", "ripgrep"}}
	}
	sudo := []string{"sudo", "-n"}
	if os.Geteuid() == 0 {
		sudo = nil
	}
	with := func(c ...string) []string { return append(append([]string{}, sudo...), c...) }
	return [][]string{
		{"brew", "install", "ripgrep"},
		with("apt-get", "install", "-y", "ripgrep"),
		with("dnf", "install", "-y", "ripgrep"),
		with("pacman", "-S", "--noconfirm", "ripgrep"),
		with("apk", "add", "ripgrep"),
		with("zypper", "--non-interactive", "install", "ripgrep"),
	}
}
