package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// releaseServer publishes tag with a binary and checksums; the handlers can
// be broken per test through the fields.
type releaseServer struct {
	srv                 *httptest.Server
	tag                 string
	bin                 []byte
	sums                string
	latestStatus        int
	binStatus           int
	sumsStatus          int
	noAsset, noChecksum bool
	hits                atomic.Int32
}

func newReleaseServer(t *testing.T) *releaseServer {
	t.Helper()
	rs := &releaseServer{tag: "v9.9.9", bin: []byte("new-binary")}
	sum := sha256.Sum256(rs.bin)
	asset := expectedAssetName(runtime.GOOS, runtime.GOARCH)
	rs.sums = hex.EncodeToString(sum[:]) + "  *" + asset + "\n"
	rs.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rs.hits.Add(1)
		status := map[string]int{"/latest": rs.latestStatus, "/bin": rs.binStatus, "/sums": rs.sumsStatus}[r.URL.Path]
		if status != 0 {
			w.WriteHeader(status)
			return
		}
		switch r.URL.Path {
		case "/latest":
			assets := []map[string]string{}
			if !rs.noAsset {
				assets = append(assets, map[string]string{"name": asset, "browser_download_url": rs.srv.URL + "/bin"})
			}
			if !rs.noChecksum {
				assets = append(assets, map[string]string{"name": "checksums.txt", "browser_download_url": rs.srv.URL + "/sums"})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": rs.tag, "assets": assets})
		case "/bin":
			_, _ = w.Write(rs.bin)
		case "/sums":
			_, _ = w.Write([]byte(rs.sums))
		case "/garbled":
			_, _ = w.Write([]byte("{"))
		}
	}))
	t.Cleanup(rs.srv.Close)
	t.Setenv("AXON_RELEASE_API", rs.srv.URL+"/latest")
	return rs
}

// fakeExe points executable at a temp "installed" binary.
func fakeExe(t *testing.T, dir string) string {
	t.Helper()
	exe := filepath.Join(dir, "axon-installed")
	if err := os.WriteFile(exe, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := executable
	executable = func() (string, error) { return exe, nil }
	t.Cleanup(func() { executable = old })
	return exe
}

func TestPerformUpdateFailurePaths(t *testing.T) {
	rs := newReleaseServer(t)
	dir := t.TempDir()
	exe := filepath.Join(dir, "axon")
	_ = os.WriteFile(exe, []byte("old"), 0o755)
	state := filepath.Join(dir, "state.json")
	pass := func(context.Context, string, bool) error { return nil }
	upd := func(mut func(*updateOptions)) (string, error) {
		o := updateOptions{APIURL: rs.srv.URL + "/latest", CurrentVer: "v1.0.0", ExePath: exe, StatePath: state, SmokeRunner: pass}
		if mut != nil {
			mut(&o)
		}
		return performUpdate(context.Background(), o)
	}

	rs.latestStatus = 500
	if _, err := upd(nil); err == nil || !strings.Contains(err.Error(), "http 500") {
		t.Errorf("api 500 = %v", err)
	}
	rs.latestStatus = 0
	if _, err := upd(func(o *updateOptions) { o.APIURL = rs.srv.URL + "/garbled" }); err == nil {
		t.Error("garbled release must fail")
	}
	if _, err := upd(func(o *updateOptions) { o.APIURL = "://bad" }); err == nil {
		t.Error("bad url must fail")
	}
	if _, err := upd(func(o *updateOptions) { o.APIURL = "http://127.0.0.1:1/latest" }); err == nil {
		t.Error("unreachable api must fail")
	}

	rs.tag = ""
	if msg, _ := upd(nil); !strings.Contains(msg, "no published releases") {
		t.Errorf("no tag = %q", msg)
	}
	rs.tag = "v9.9.9"
	if msg, _ := upd(func(o *updateOptions) { o.CurrentVer = "9.9.9" }); !strings.Contains(msg, "up to date") {
		t.Errorf("same version = %q", msg)
	}
	if msg, _ := upd(func(o *updateOptions) { o.CheckOnly = true }); !strings.Contains(msg, "update available") {
		t.Errorf("check only = %q", msg)
	}

	rs.noAsset = true
	if _, err := upd(nil); err == nil || !strings.Contains(err.Error(), "has no asset") {
		t.Errorf("no asset = %v", err)
	}
	rs.noAsset = false

	rs.binStatus = 404
	if _, err := upd(nil); err == nil || !strings.Contains(err.Error(), "download") {
		t.Errorf("download 404 = %v", err)
	}
	rs.binStatus = 0
	if _, err := upd(func(o *updateOptions) { o.ExePath = filepath.Join(dir, "missing", "axon") }); err == nil {
		t.Error("unwritable candidate must fail")
	}

	rs.sumsStatus = 500
	if _, err := upd(nil); err == nil || !strings.Contains(err.Error(), "verify checksum") {
		t.Errorf("checksum 500 = %v", err)
	}
	rs.sumsStatus = 0
	good := rs.sums
	rs.sums = "abc other-file\n"
	if _, err := upd(nil); err == nil || !strings.Contains(err.Error(), "not listed") {
		t.Errorf("unlisted = %v", err)
	}
	rs.sums = strings.Repeat("0", 64) + "  " + expectedAssetName(runtime.GOOS, runtime.GOARCH) + "\n"
	if _, err := upd(nil); err == nil || !strings.Contains(err.Error(), "sha256 mismatch") {
		t.Errorf("mismatch = %v", err)
	}
	rs.sums = good

	// A swap that cannot replace the binary still records the check.
	// The smoke runner removes the candidate, so the rename has nothing to move.
	_ = os.Remove(state)
	vanish := func(_ context.Context, cand string, _ bool) error { return os.Remove(cand) }
	if _, err := upd(func(o *updateOptions) { o.SmokeRunner = vanish; o.Force = true }); err == nil || !strings.Contains(err.Error(), "swap binary") {
		t.Errorf("swap of a vanished candidate = %v", err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "old" {
		t.Errorf("failed swap lost the old binary: %q", b)
	}
	if loadUpdateState(state).LastCheck.IsZero() {
		t.Error("failed swap did not record the check")
	}

	// Without a checksum asset the download is trusted as is; the default
	// HTTP client and smoke runner are used when none is given.
	rs.noChecksum = true
	t.Setenv("AXON_TEST_FAKE_CANDIDATE", "ok")
	if msg, err := upd(func(o *updateOptions) { o.SmokeRunner = nil; o.SkipModelTest = true; o.Force = true }); err == nil || !strings.Contains(err.Error(), "smoke") {
		// "new-binary" is not executable, so the real smoke runner fails it.
		t.Errorf("real smoke runner on junk = %q, %v", msg, err)
	}
}

func TestDownloadAndChecksumRequestErrors(t *testing.T) {
	ctx := context.Background()
	c := http.DefaultClient
	if _, err := downloadFile(ctx, c, "://bad", filepath.Join(t.TempDir(), "x")); err == nil {
		t.Error("bad download url")
	}
	if _, err := downloadFile(ctx, c, "http://127.0.0.1:1/x", filepath.Join(t.TempDir(), "x")); err == nil {
		t.Error("unreachable download")
	}
	if _, err := fetchChecksum(ctx, c, "://bad", "a"); err == nil {
		t.Error("bad checksum url")
	}
	if _, err := fetchChecksum(ctx, c, "http://127.0.0.1:1/x", "a"); err == nil {
		t.Error("unreachable checksum")
	}
	// A body cut short fails the copy.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		_, _ = w.Write([]byte("short"))
	}))
	defer srv.Close()
	if _, err := downloadFile(ctx, c, srv.URL, filepath.Join(t.TempDir(), "x")); err == nil {
		t.Error("truncated body must fail")
	}
}

func TestRunCandidateSmokeTest(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for mode, want := range map[string]string{
		"ok":          "",
		"failversion": "-version failed",
		"badversion":  "output unexpected",
		"failmodel":   "smoke test failed",
		"empty":       "empty output",
	} {
		t.Setenv("AXON_TEST_FAKE_CANDIDATE", mode)
		err := runCandidateSmokeTest(ctx, self, false)
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: %v, want %q", mode, err, want)
		}
	}
	t.Setenv("AXON_TEST_FAKE_CANDIDATE", "ok")
	if err := runCandidateSmokeTest(ctx, self, true); err != nil {
		t.Errorf("skip model: %v", err)
	}
	t.Setenv("TMP", filepath.Join(t.TempDir(), "missing"))
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "missing"))
	if err := runCandidateSmokeTest(ctx, self, false); err == nil {
		t.Error("no temp dir must fail")
	}
}

func TestAtomicSwapRestoresOnFailure(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "axon")
	_ = os.WriteFile(exe, []byte("old"), 0o755)
	if err := atomicSwapBinary(exe, filepath.Join(dir, "missing")); err == nil {
		t.Fatal("missing candidate must fail")
	}
	if b, _ := os.ReadFile(exe); string(b) != "old" {
		t.Errorf("old binary not restored: %q", b)
	}
	// Nothing installed yet: the candidate just moves in.
	_ = os.WriteFile(filepath.Join(dir, "cand"), []byte("new"), 0o755)
	fresh := filepath.Join(dir, "fresh")
	if err := atomicSwapBinary(fresh, filepath.Join(dir, "cand")); err != nil {
		t.Fatal(err)
	}
}

func TestUpdateCmdAndAutoUpdate(t *testing.T) {
	e := newCLIEnv(t)
	rs := newReleaseServer(t)
	exe := fakeExe(t, e.root)
	t.Setenv("AXON_TEST_FAKE_CANDIDATE", "ok")

	if err := updateCmd([]string{"-nope"}); err == nil {
		t.Error("bad flag must fail")
	}
	out, _ := captureStdout(t, func() {
		if err := updateCmd([]string{"-check"}); err != nil {
			t.Error(err)
		}
	})
	if !strings.Contains(out, "update available") {
		t.Errorf("check = %q", out)
	}
	rs.latestStatus = 500
	if err := updateCmd(nil); err == nil {
		t.Error("api failure must surface")
	}
	rs.latestStatus = 0

	// Auto-update: off by env, off for dev builds, then runs on every start.
	statePath := defaultUpdateStatePath()
	_ = os.Remove(statePath)
	hits := rs.hits.Load()
	startAutoUpdate() // AXON_NO_AUTO_UPDATE=1
	t.Setenv("AXON_NO_AUTO_UPDATE", "")
	startAutoUpdate() // version is dev
	if rs.hits.Load() != hits {
		t.Fatal("auto-update ran while disabled")
	}
	t.Setenv("AXON_AUTO_UPDATE_DEV", "1")
	saveUpdateState(statePath, updateState{})
	// The download is not a real binary, so the smoke test keeps the old one.
	startAutoUpdate()
	if rs.hits.Load() == hits {
		t.Error("auto-update did not check")
	}
	if b, _ := os.ReadFile(exe); string(b) != "old-binary" {
		t.Errorf("installed binary changed: %q", b)
	}

	// A network that does not answer holds up a start for a moment only.
	slow := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	defer slow.Close()
	defer slow.CloseClientConnections()
	api := os.Getenv("AXON_RELEASE_API")
	t.Setenv("AXON_RELEASE_API", slow.URL)
	saveUpdateState(statePath, updateState{})
	began := time.Now()
	startAutoUpdate()
	if d := time.Since(began); d > 2*time.Second {
		t.Errorf("the start waited %v", d)
	}
	slow.CloseClientConnections() // let what goes on behind it finish
	for end := time.Now().Add(20 * time.Second); loadUpdateState(statePath).LastCheck.IsZero(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the check behind a slow start never ended")
		}
	}
	t.Setenv("AXON_RELEASE_API", api)

	old := executable
	executable = func() (string, error) { return "", errors.New("no exe") }
	saveUpdateState(statePath, updateState{})
	startAutoUpdate()
	cleanupOldBinary()
	if err := updateCmd(nil); err == nil || !strings.Contains(err.Error(), "locate executable") {
		t.Errorf("no exe = %v", err)
	}
	executable = old

	_ = os.WriteFile(exe+".old", nil, 0o644)
	cleanupOldBinary()
	if _, err := os.Stat(exe + ".old"); !os.IsNotExist(err) {
		t.Error(".old not removed")
	}

	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	if defaultUpdateStatePath() != "" {
		t.Error("no user dir means no state path")
	}
	t.Setenv("AXON_RELEASE_API", "")
	if releaseAPIURL() != defaultReleaseURL {
		t.Error("default release API")
	}
}

func TestUpdateCmdInstallsAVerifiedRelease(t *testing.T) {
	e := newCLIEnv(t)
	rs := newReleaseServer(t)
	self, _ := os.Executable()
	data, _ := os.ReadFile(self)
	rs.bin = data
	sum := sha256.Sum256(data)
	rs.sums = hex.EncodeToString(sum[:]) + "  " + expectedAssetName(runtime.GOOS, runtime.GOARCH) + "\n"
	exe := fakeExe(t, e.root)
	t.Setenv("AXON_TEST_FAKE_CANDIDATE", "ok")
	out, _ := captureStdout(t, func() {
		if err := updateCmd(nil); err != nil {
			t.Error(err)
		}
	})
	if !strings.Contains(out, "updated") {
		t.Errorf("out = %q", out)
	}
	if b, _ := os.ReadFile(exe); len(b) != len(data) {
		t.Error("binary not swapped")
	}
}
