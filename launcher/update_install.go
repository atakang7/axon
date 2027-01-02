package launcher

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/atakang7/axon/acp/piece"
)

func expectedAssetName(goos, goarch string) string {
	ext := ""
	if goos == "windows" {
		ext = ".exe"
	}
	return fmt.Sprintf("axon_%s_%s%s", goos, goarch, ext)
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
	binURL, checksumURL := rel.url(assetName), rel.url("checksums.txt")
	if binURL == "" {
		saveUpdateState(opts.StatePath, st)
		return "", fmt.Errorf("update: release %s has no asset %q", rel.TagName, assetName)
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
		st.FailedVersion = rel.TagName
		st.FailedModelTest = !opts.SkipModelTest
		saveUpdateState(opts.StatePath, st)
		return "", fmt.Errorf("update: candidate %s failed smoke test (%v); kept %s", rel.TagName, err, opts.CurrentVer)
	}

	// The launcher last: whoever starts it meets the others in its release.
	put, drop, err := stage(ctx, opts.HTTPClient, rel, opts.ExePath)
	if err != nil {
		_ = os.Remove(candidate)
		saveUpdateState(opts.StatePath, st)
		return "", fmt.Errorf("update: %w", err)
	}
	if err := put(); err != nil {
		drop()
		_ = os.Remove(candidate)
		saveUpdateState(opts.StatePath, st)
		return "", fmt.Errorf("update: swap %w", err)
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
	return releaseAt(strings.TrimSuffix(url, "latest")+"download/"+tag+"/", tag), nil
}

// releaseAt is the release whose files are under base.
func releaseAt(base, tag string) *releaseInfo {
	rel := &releaseInfo{TagName: tag}
	names := []string{expectedAssetName(runtime.GOOS, runtime.GOARCH), "checksums.txt"}
	for _, name := range piece.All {
		names = append(names, pieceAsset(name))
	}
	for _, name := range names {
		rel.Assets = append(rel.Assets, struct {
			Name               string `json:"name"`
			BrowserDownloadURL string `json:"browser_download_url"`
		}{name, base + name})
	}
	return rel
}

// url is where the file called name is, or "" when the release has none.
func (r *releaseInfo) url(name string) string {
	for _, a := range r.Assets {
		if a.Name == name {
			return a.BrowserDownloadURL
		}
	}
	return ""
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

// runCandidateSmokeTest proves the downloaded binary executes cleanly and,
// unless skipModel is set, completes a trivial 1-turn prompt with the default model.
func runCandidateSmokeTest(ctx context.Context, candidatePath string, skipModel bool) error {
	vctx, vcancel := context.WithTimeout(ctx, 5*time.Second)
	defer vcancel()
	vcmd := exec.CommandContext(vctx, candidatePath, "-version")
	vcmd.Env = append(os.Environ(), "AXON_NO_AUTO_UPDATE=1")
	out, err := vcmd.CombinedOutput()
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
	if err := os.Rename(candidatePath, exePath); err != nil {
		if hadOld {
			_ = os.Rename(backup, exePath)
		}
		return err
	}
	_ = os.Remove(backup) // best-effort; on Windows may stay until next startup cleanupOldBinary()
	return nil
}
