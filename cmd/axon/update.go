package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/atakang7/axon/v2/coder/config"
	envcli "github.com/atakang7/axon/v2/daemon/cli"
	"github.com/atakang7/axon/v2/internal/fresh"
)

const (
	// The release page, not the API: GitHub allows only 60 API calls an hour,
	// which a check every minute would use up.
	defaultReleaseURL   = "https://github.com/atakang7/axon/releases/latest"
	justUpdatedEnv      = "AXON_JUST_UPDATED"
	autoUpdateWait      = 3 * time.Second
	releaseCheckEvery   = time.Minute
	smokeTestTimeout    = 25 * time.Second
	updateDownloadLimit = 128 << 20 // 128 MiB safety ceiling
)

// updatedPrefix starts performUpdate's message when the binary was replaced.
const updatedPrefix = "axon updated: "

type updateState struct {
	LastCheck     time.Time `json:"last_check"`
	FailedVersion string    `json:"failed_version,omitempty"`
	// FailedModelTest: the failure was the model turn, which says nothing
	// about the binary, so an update that skips that turn still takes it.
	FailedModelTest bool   `json:"failed_model_test,omitempty"`
	LastUpdatedTo   string `json:"last_updated_to,omitempty"`
}

type releaseInfo struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

type updateOptions struct {
	APIURL        string
	CurrentVer    string
	ExePath       string
	StatePath     string
	CheckOnly     bool
	SkipModelTest bool
	Force         bool
	HTTPClient    *http.Client
	SmokeRunner   func(ctx context.Context, candidatePath string, skipModel bool) error
}

// executable is os.Executable; a variable so tests update a temp binary,
// never the one running them.
var executable = os.Executable

// cleanupOldBinary removes any leftover .old binary from a previous Windows swap.
func cleanupOldBinary() {
	exe, err := executable()
	if err != nil || exe == "" {
		return
	}
	_ = os.Remove(exe + ".old")
	if olds, _ := filepath.Glob(exe + ".old.*"); len(olds) > 0 {
		for _, o := range olds {
			_ = os.Remove(o)
		}
	}
	// Downloads left by an axon that was stopped halfway.
	news, _ := filepath.Glob(exe + ".new.*")
	for _, n := range news {
		if fi, err := os.Stat(n); err == nil && time.Since(fi.ModTime()) > 10*time.Minute {
			_ = os.Remove(n)
		}
	}
}

// startAutoUpdate runs a non-blocking background check for a newer stable release.
// If found, it downloads, verifies SHA256, runs a live smoke test with the default
// model, and atomically swaps the binary (rolling back cleanly on any failure).
func startAutoUpdate() {
	if os.Getenv("AXON_NO_AUTO_UPDATE") == "1" {
		return
	}
	if version == "dev" && os.Getenv("AXON_AUTO_UPDATE_DEV") != "1" {
		return
	}
	statePath := defaultUpdateStatePath()
	exe, err := executable()
	if err != nil || exe == "" {
		return
	}
	updated := os.Getenv(justUpdatedEnv) == "1" // this start is the restart into an update
	_ = os.Unsetenv(justUpdatedEnv)
	if updated || heldAt(exe) == normalizeVersion(version) {
		return
	}
	// Checked on every start. The check gets autoUpdateWait; if a newer
	// release is swapped in within it, axon restarts into it right away.
	// A slower network still finishes in the background, so the update
	// is in place by the next start: the wait can never starve it.
	done := make(chan bool, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		msg, _ := performUpdate(ctx, updateOptions{
			APIURL:        releaseAPIURL(),
			CurrentVer:    version,
			ExePath:       exe,
			StatePath:     statePath,
			SkipModelTest: true,
		})
		done <- strings.HasPrefix(msg, updatedPrefix)
	}()
	select {
	case swapped := <-done:
		if swapped {
			restartInto(exe)
		}
	case <-time.After(autoUpdateWait):
	}
}

// installReleases installs each new release as it comes, until ctx ends.
func installReleases(ctx context.Context, notice func(string)) {
	ticker := time.NewTicker(releaseCheckEvery)
	defer ticker.Stop()
	watchReleases(ctx, ticker.C, notice, installUpdate)
}

// takeReleases installs each new release while a program without a window of
// its own (the daemon, Voice, Mobile) stays on. The daemon does it, not its
// supervisor, which may be an older axon that does not.
func takeReleases() {
	if os.Getenv("AXON_NO_AUTO_UPDATE") == "1" || version == "dev" ||
		(len(os.Args) > 1 && (os.Args[1] == "tools" || os.Args[1] == "chrome" || os.Args[1] == "pc-helper" || os.Args[1] == "env" && !isDaemonChild())) {
		return
	}
	go installReleases(context.Background(), func(line string) { log.Print(line) })
}

func isDaemonChild() bool {
	return len(os.Args) > 1 && os.Args[1] == "env" && os.Getenv(envcli.ChildEnv) == "1"
}

// startNext starts the axon that took this one's place.
func startNext(exe string) error {
	switch {
	case isDaemonChild():
		return nil // the supervisor does
	case len(os.Args) > 1 && (os.Args[1] == "env" || os.Args[1] == "voice"):
		return fresh.Become(exe)
	}
	restartInto(exe) // in the same terminal
	return errors.New("the new axon did not start; run it again")
}

// watchReleases checks for a newer release on every tick while axon runs and
// installs it, once per release: a running task is never touched.
func watchReleases(ctx context.Context, tick <-chan time.Time, say func(string), install func() string) {
	client := &http.Client{Timeout: 20 * time.Second}
	told := version
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick:
		}
		if held() {
			continue
		}
		rel, err := fetchLatestRelease(ctx, client, releaseAPIURL())
		if err != nil || rel.TagName == "" || !olderThan(told, rel.TagName) {
			continue
		}
		told = rel.TagName
		// Installed now, without asking; whatever runs here moves to it once idle.
		say(install())
	}
}

// installUpdate is /update: it installs the latest release for the next start.
func installUpdate() string {
	exe, err := executable()
	if err != nil {
		return "update: locate executable: " + err.Error()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	msg, err := performUpdate(ctx, updateOptions{
		APIURL:        releaseAPIURL(),
		CurrentVer:    version,
		ExePath:       exe,
		StatePath:     defaultUpdateStatePath(),
		SkipModelTest: true,
	})
	if err != nil {
		return err.Error()
	}
	if strings.HasPrefix(msg, updatedPrefix) {
		msg += ". Axon moves to it as soon as it is idle."
	}
	return msg
}

// heldAt is the version the user deliberately picked for this binary in the UI's
// version list, or "". It sits next to the binary, as <axon>.hold, and an update
// removes it.
func heldAt(exe string) string {
	b, err := os.ReadFile(exe + ".hold")
	if err != nil {
		return ""
	}
	return normalizeVersion(string(b))
}

// held reports whether the user picked the version of this binary, so nothing
// replaces it unasked.
func held() bool {
	exe, err := executable()
	return err == nil && heldAt(exe) != ""
}

// restartInto runs the freshly swapped binary with the same arguments and
// exits with its code, so the user lands in the new version without asking.
func restartInto(exe string) {
	// On Unix axon becomes the new binary, so whoever started it still holds the
	// right process. Windows has no exec and falls through to a child process.
	env := append(os.Environ(), justUpdatedEnv+"=1")
	_ = syscall.Exec(exe, append([]string{exe}, os.Args[1:]...), env)
	cmd := exec.Command(exe, os.Args[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = env
	if err := cmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			os.Exit(ee.ExitCode())
		}
		return // could not start it: carry on in this version
	}
	os.Exit(0)
}

func updateCmd(args []string) error {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	checkOnly := fs.Bool("check", false, "check whether a newer release exists without installing")
	skipModel := fs.Bool("no-model-test", false, "skip the 1-turn default-model smoke test before swapping")
	force := fs.Bool("force", false, "reinstall even if already on the latest version or previously failed")
	if err := fs.Parse(args); err != nil {
		return err
	}
	exe, err := executable()
	if err != nil {
		return fmt.Errorf("update: locate executable: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	msg, err := performUpdate(ctx, updateOptions{
		APIURL:        releaseAPIURL(),
		CurrentVer:    version,
		ExePath:       exe,
		StatePath:     defaultUpdateStatePath(),
		CheckOnly:     *checkOnly,
		SkipModelTest: *skipModel,
		Force:         *force,
	})
	if err != nil {
		return err
	}
	fmt.Println(msg)
	return nil
}

func releaseAPIURL() string {
	if u := strings.TrimSpace(os.Getenv("AXON_RELEASE_API")); u != "" {
		return u
	}
	return defaultReleaseURL
}

func defaultUpdateStatePath() string {
	dir := config.UserDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "update-state.json")
}

func loadUpdateState(path string) updateState {
	var st updateState
	if path == "" {
		return st
	}
	b, err := os.ReadFile(path)
	if err == nil {
		_ = json.Unmarshal(b, &st)
	}
	return st
}

func saveUpdateState(path string, st updateState) {
	if path == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	b, err := json.MarshalIndent(st, "", "  ")
	if err == nil {
		_ = os.WriteFile(path, append(b, '\n'), 0o644)
	}
}

func normalizeVersion(v string) string {
	return strings.TrimPrefix(strings.TrimSpace(v), "v")
}
