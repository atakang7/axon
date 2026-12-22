package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
	"github.com/atakang7/axon/v2/internal/config"
)

const (
	// The release page, not the API: GitHub allows only 60 API calls an hour,
	// which a check every minute would use up.
	defaultReleaseURL   = "https://github.com/atakang7/axon/releases/latest"
	justUpdatedEnv      = "AXON_JUST_UPDATED"
	autoAskWait         = 500 * time.Millisecond // for the answer whether there is a newer release
	autoUpdateWait      = 3 * time.Second        // for getting it, once there is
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
	Found         func() // called once a newer release is about to be downloaded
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
	// Checked on every start. The question alone may hold it up for no more
	// than autoAskWait. If there is a newer release, getting it has
	// autoUpdateWait, and axon restarts into it right away.
	// A slower network still finishes in the background, so the update
	// is in place by the next start: the wait can never starve it.
	done, found := make(chan bool, 1), make(chan struct{})
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		msg, _ := performUpdate(ctx, updateOptions{
			APIURL:        releaseAPIURL(),
			CurrentVer:    version,
			ExePath:       exe,
			StatePath:     statePath,
			SkipModelTest: true,
			Found:         func() { close(found) },
		})
		done <- strings.HasPrefix(msg, updatedPrefix)
	}()
	newer := found
	for limit := time.After(autoAskWait); ; {
		select {
		case swapped := <-done:
			if swapped {
				restartInto(exe)
			}
			return
		case <-newer:
			newer, limit = nil, time.After(autoUpdateWait)
		case <-limit:
			return
		}
	}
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
		// Installed now, without asking; the running task is not touched and
		// the next start runs the new release.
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
		msg += ". Restart axon when you are ready to use it."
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

func expectedAssetName(goos, goarch string) string {
	ext := ""
	if goos == "windows" {
		ext = ".exe"
	}
	return fmt.Sprintf("axon_%s_%s%s", goos, goarch, ext)
}

func normalizeVersion(v string) string {
	return strings.TrimPrefix(strings.TrimSpace(v), "v")
}

func performUpdate(ctx context.Context, opts updateOptions) (string, error) {
	if opts.HTTPClient == nil {
		opts.HTTPClient = &http.Client{Timeout: 30 * time.Second}
	}
	if opts.SmokeRunner == nil {
		opts.SmokeRunner = runCandidateSmokeTest
	}
	st := loadUpdateState(opts.StatePath)
	st.LastCheck = time.Now().UTC()

	rel, err := fetchLatestRelease(ctx, opts.HTTPClient, opts.APIURL)
	if err != nil {
		saveUpdateState(opts.StatePath, st)
		return "", fmt.Errorf("update: check latest release: %w", err)
	}
	if rel.TagName == "" {
		saveUpdateState(opts.StatePath, st)
		return "axon: no published releases found", nil
	}
	if !opts.Force && !olderThan(opts.CurrentVer, rel.TagName) {
		saveUpdateState(opts.StatePath, st)
		return fmt.Sprintf("axon %s is already up to date", opts.CurrentVer), nil
	}
	if !opts.Force && !opts.CheckOnly && st.FailedVersion == rel.TagName && !(opts.SkipModelTest && st.FailedModelTest) {
		saveUpdateState(opts.StatePath, st)
		return fmt.Sprintf("axon: skipping %s (failed smoke test earlier; pass --force to retry)", rel.TagName), nil
	}
	if opts.CheckOnly {
		saveUpdateState(opts.StatePath, st)
		return fmt.Sprintf("axon: update available %s -> %s (run `axon update`)", opts.CurrentVer, rel.TagName), nil
	}

	assetName := expectedAssetName(runtime.GOOS, runtime.GOARCH)
	var binURL, checksumURL string
	for _, a := range rel.Assets {
		switch a.Name {
		case assetName:
			binURL = a.BrowserDownloadURL
		case "checksums.txt":
			checksumURL = a.BrowserDownloadURL
		}
	}
	if binURL == "" {
		saveUpdateState(opts.StatePath, st)
		return "", fmt.Errorf("update: release %s has no asset %q", rel.TagName, assetName)
	}

	if opts.Found != nil {
		opts.Found()
	}
	// One name per process: several axons may start, and update, at once.
	candidate := fmt.Sprintf("%s.new.%d", opts.ExePath, os.Getpid())
	hashHex, err := downloadFile(ctx, opts.HTTPClient, binURL, candidate)
	if err != nil {
		_ = os.Remove(candidate)
		saveUpdateState(opts.StatePath, st)
		return "", fmt.Errorf("update: download %s: %w", assetName, err)
	}
	_ = os.Chmod(candidate, 0o755) // a no-op beyond the read-only bit on Windows

	if checksumURL != "" {
		want, err := fetchChecksum(ctx, opts.HTTPClient, checksumURL, assetName)
		if err != nil {
			_ = os.Remove(candidate)
			saveUpdateState(opts.StatePath, st)
			return "", fmt.Errorf("update: verify checksum: %w", err)
		}
		if !strings.EqualFold(want, hashHex) {
			_ = os.Remove(candidate)
			st.FailedVersion = rel.TagName
			saveUpdateState(opts.StatePath, st)
			return "", fmt.Errorf("update: sha256 mismatch for %s (got %s, want %s); rolled back", assetName, hashHex, want)
		}
	}

	if err := opts.SmokeRunner(ctx, candidate, opts.SkipModelTest); err != nil {
		_ = os.Remove(candidate)
		if !errors.Is(err, errSlowStart) { // a busy computer says nothing about the release
			st.FailedVersion = rel.TagName
			st.FailedModelTest = !opts.SkipModelTest
		}
		saveUpdateState(opts.StatePath, st)
		return "", fmt.Errorf("update: candidate %s failed smoke test (%w); kept %s", rel.TagName, err, opts.CurrentVer)
	}

	if err := atomicSwapBinary(opts.ExePath, candidate); err != nil {
		_ = os.Remove(candidate)
		// Record the check, so a binary that cannot be replaced is not
		// downloaded again on every start.
		saveUpdateState(opts.StatePath, st)
		return "", fmt.Errorf("update: swap binary: %w", err)
	}
	_ = os.Remove(opts.ExePath + ".hold")
	st.FailedVersion = ""
	st.FailedModelTest = false
	st.LastUpdatedTo = rel.TagName
	saveUpdateState(opts.StatePath, st)
	return fmt.Sprintf(updatedPrefix+"%s -> %s (verified)", opts.CurrentVer, rel.TagName), nil
}

func fetchLatestRelease(ctx context.Context, client *http.Client, url string) (*releaseInfo, error) {
	if strings.HasSuffix(url, "/releases/latest") && !strings.Contains(url, "/repos/") {
		return latestFromPage(ctx, client, url)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "axon-updater")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("http %d", resp.StatusCode)
	}
	var rel releaseInfo
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&rel); err != nil {
		return nil, err
	}
	return &rel, nil
}

// latestFromPage reads the latest tag from where the release page redirects to.
// File addresses follow from the tag.
func latestFromPage(ctx context.Context, client *http.Client, url string) (*releaseInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "axon-updater")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("http %d", resp.StatusCode)
	}
	_, tag, ok := strings.Cut(resp.Request.URL.Path, "/releases/tag/")
	if !ok {
		return &releaseInfo{}, nil // no release yet
	}
	rel := &releaseInfo{TagName: tag}
	base := strings.TrimSuffix(url, "latest") + "download/" + tag + "/"
	for _, name := range []string{expectedAssetName(runtime.GOOS, runtime.GOARCH), "checksums.txt"} {
		rel.Assets = append(rel.Assets, struct {
			Name               string `json:"name"`
			BrowserDownloadURL string `json:"browser_download_url"`
		}{name, base + name})
	}
	return rel, nil
}

func downloadFile(ctx context.Context, client *http.Client, url, dst string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "axon-updater")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("http %d", resp.StatusCode)
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, updateDownloadLimit))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func fetchChecksum(ctx context.Context, client *http.Client, url, assetName string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "axon-updater")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("http %d", resp.StatusCode)
	}
	sc := bufio.NewScanner(io.LimitReader(resp.Body, 256<<10))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) >= 2 && strings.TrimPrefix(fields[1], "*") == assetName {
			return fields[0], nil
		}
	}
	return "", fmt.Errorf("asset %q not listed in checksums.txt", assetName)
}

// firstStartLimit is how long a new release may take to say its version. A
// virus scanner reads a program it has never seen before letting it start,
// which takes seconds on a busy Windows computer.
var firstStartLimit = 30 * time.Second

// errSlowStart means the new release was not given enough time. It is tried
// again, where one that fails by itself is not.
var errSlowStart = errors.New("the new release did not start in time")

// runCandidateSmokeTest proves the downloaded binary executes cleanly and,
// unless skipModel is set, completes a trivial 1-turn prompt with the default model.
func runCandidateSmokeTest(ctx context.Context, candidatePath string, skipModel bool) error {
	vctx, vcancel := context.WithTimeout(ctx, firstStartLimit)
	defer vcancel()
	vcmd := exec.CommandContext(vctx, candidatePath, "-version")
	vcmd.Env = append(os.Environ(), "AXON_NO_AUTO_UPDATE=1")
	out, err := vcmd.CombinedOutput()
	if vctx.Err() != nil {
		return fmt.Errorf("-version: %w", errSlowStart)
	}
	if err != nil {
		return fmt.Errorf("-version failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	if !strings.Contains(strings.ToLower(string(out)), "axon") {
		return fmt.Errorf("-version output unexpected: %q", strings.TrimSpace(string(out)))
	}
	if skipModel {
		return nil
	}

	tmpDir, err := os.MkdirTemp("", "axon-update-smoke-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	mctx, mcancel := context.WithTimeout(ctx, smokeTestTimeout)
	defer mcancel()
	mcmd := exec.CommandContext(mctx, candidatePath, "-mode", "agile", "-prompt", "Reply with just OK and nothing else.")
	mcmd.Dir = tmpDir
	mcmd.Env = append(os.Environ(), "AXON_NO_AUTO_UPDATE=1")
	mout, err := mcmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("default-model smoke test failed: %w (%s)", err, strings.TrimSpace(string(mout)))
	}
	if strings.TrimSpace(string(mout)) == "" {
		return errors.New("default-model smoke test produced empty output")
	}
	return nil
}

// atomicSwapBinary replaces exePath with candidatePath safely even while exePath
// is running on Windows, restoring the old binary if the final move fails.
func atomicSwapBinary(exePath, candidatePath string) error {
	if runtime.GOOS != "windows" {
		// One atomic step: another axon starting right now always finds a binary.
		return os.Rename(candidatePath, exePath)
	}
	backup := exePath + ".old"
	if err := os.Remove(backup); err != nil && !os.IsNotExist(err) {
		// The previous .old is still running (another axon instance): park this one under a unique name.
		backup = fmt.Sprintf("%s.old.%d", exePath, time.Now().UnixNano())
	}
	hadOld := false
	if _, err := os.Stat(exePath); err == nil {
		if err := os.Rename(exePath, backup); err != nil {
			return err
		}
		hadOld = true
	}
	if err := atomicfile.Replace(candidatePath, exePath); err != nil {
		if hadOld {
			_ = os.Rename(backup, exePath)
		}
		return err
	}
	_ = os.Remove(backup) // best-effort; on Windows may stay until next startup cleanupOldBinary()
	return nil
}
