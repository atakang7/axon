package main

import (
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

	"github.com/atakang7/axon/v2/internal/update"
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
	asset := update.Asset(runtime.GOOS, runtime.GOARCH)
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
	_ = os.Remove(statePath)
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
	_ = os.Remove(statePath)
	began := time.Now()
	startAutoUpdate()
	if d := time.Since(began); d > 2*time.Second {
		t.Errorf("the start waited %v", d)
	}
	slow.CloseClientConnections() // let what goes on behind it finish
	for end := time.Now().Add(20 * time.Second); !there(statePath); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the check behind a slow start never ended")
		}
	}
	t.Setenv("AXON_RELEASE_API", api)

	old := executable
	executable = func() (string, error) { return "", errors.New("no exe") }
	_ = os.Remove(statePath)
	startAutoUpdate()
	if err := updateCmd(nil); err == nil || !strings.Contains(err.Error(), "locate executable") {
		t.Errorf("no exe = %v", err)
	}
	executable = old

	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	if defaultUpdateStatePath() != "" {
		t.Error("no user dir means no state path")
	}
	t.Setenv("AXON_RELEASE_API", "")
	if releaseAPIURL() != update.Page {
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
	rs.sums = hex.EncodeToString(sum[:]) + "  " + update.Asset(runtime.GOOS, runtime.GOARCH) + "\n"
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

func there(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
