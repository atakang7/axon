package launcher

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

	"github.com/atakang7/axon/acp/piece"
)

func TestPerformUpdateSwapsOnPassAndRollsBackOnSmokeFailure(t *testing.T) {
	newBytes := []byte("new-axon-binary-v1.2.3")
	sum := sha256.Sum256(newBytes)
	hexSum := hex.EncodeToString(sum[:])
	asset := expectedAssetName(runtime.GOOS, runtime.GOARCH)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v1.2.3",
				"assets": []map[string]string{
					{"name": asset, "browser_download_url": srv.URL + "/bin"},
					{"name": "checksums.txt", "browser_download_url": srv.URL + "/sums"},
				},
			})
		case "/bin":
			_, _ = w.Write(newBytes)
		case "/sums":
			_, _ = w.Write([]byte(hexSum + "  " + asset + "\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	exe := filepath.Join(dir, "axon.exe")
	state := filepath.Join(dir, "update-state.json")
	if err := os.WriteFile(exe, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Failing smoke test must keep old binary untouched and record failed_version.
	_, err := performUpdate(context.Background(), updateOptions{
		APIURL:     srv.URL + "/latest",
		CurrentVer: "v1.0.0",
		ExePath:    exe,
		StatePath:  state,
		HTTPClient: srv.Client(),
		SmokeRunner: func(ctx context.Context, candidatePath string, skipModel bool) error {
			return errors.New("boom")
		},
	})
	if err == nil || !strings.Contains(err.Error(), "smoke test") {
		t.Fatalf("expected smoke test error, got %v", err)
	}
	got, _ := os.ReadFile(exe)
	if string(got) != "old-binary" {
		t.Fatalf("exe was modified on failed smoke test: %q", string(got))
	}
	if _, err := os.Stat(exe + ".new"); !os.IsNotExist(err) {
		t.Fatalf("candidate binary was not cleaned up")
	}

	// 2. Without --force, same failed version is skipped cleanly.
	msg, err := performUpdate(context.Background(), updateOptions{
		APIURL:     srv.URL + "/latest",
		CurrentVer: "v1.0.0",
		ExePath:    exe,
		StatePath:  state,
		HTTPClient: srv.Client(),
	})
	if err != nil || !strings.Contains(msg, "skipping v1.2.3") {
		t.Fatalf("expected skip of previously failed piece.Version, got msg=%q err=%v", msg, err)
	}

	// 2b. That failure was the model turn: an update without it still swaps.
	msg, err = performUpdate(context.Background(), updateOptions{
		APIURL:        srv.URL + "/latest",
		CurrentVer:    "v1.0.0",
		ExePath:       filepath.Join(t.TempDir(), "axon"),
		StatePath:     state,
		SkipModelTest: true,
		HTTPClient:    srv.Client(),
		SmokeRunner:   func(context.Context, string, bool) error { return nil },
	})
	if strings.Contains(msg, "skipping") {
		t.Fatalf("a model-test failure blocked an update that skips the model test: %q", msg)
	}
	saveUpdateState(state, updateState{FailedVersion: "v1.2.3", FailedModelTest: true})

	// 3. With --force and passing smoke test, binary swaps atomically.
	if err := os.WriteFile(exe+".hold", []byte("v1.0.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	msg, err = performUpdate(context.Background(), updateOptions{
		APIURL:     srv.URL + "/latest",
		CurrentVer: "v1.0.0",
		ExePath:    exe,
		StatePath:  state,
		Force:      true,
		HTTPClient: srv.Client(),
		SmokeRunner: func(ctx context.Context, candidatePath string, skipModel bool) error {
			return nil
		},
	})
	if err != nil || !strings.Contains(msg, "v1.2.3") {
		t.Fatalf("expected update success, got msg=%q err=%v", msg, err)
	}
	got, _ = os.ReadFile(exe)
	if string(got) != string(newBytes) {
		t.Fatalf("exe not swapped: got %q, want %q", string(got), string(newBytes))
	}
	if heldAt(exe) != "" {
		t.Fatal("an update must release the held version")
	}
}

func TestHeldVersionIsRead(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "axon")
	if got := heldAt(exe); got != "" {
		t.Fatalf("no hold file: got %q", got)
	}
	if err := os.WriteFile(exe+".hold", []byte("v1.2.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := heldAt(exe); got != normalizeVersion("v1.2.0") {
		t.Fatalf("held version: got %q", got)
	}
}

// While axon runs, a new release is announced once and nothing is installed.
func TestWatchReleasesOnlyAsks(t *testing.T) {
	var tag atomic.Value
	tag.Store(version0)
	mux := http.NewServeMux()
	mux.HandleFunc("/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/releases/tag/"+tag.Load().(string), http.StatusFound)
	})
	mux.HandleFunc("/releases/tag/", func(http.ResponseWriter, *http.Request) {})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	t.Setenv("AXON_RELEASE_API", srv.URL+"/releases/latest")
	old := piece.Version
	piece.Version = version0
	defer func() { piece.Version = old }()

	ctx, cancel := context.WithCancel(context.Background())
	tick, said, done := make(chan time.Time), make(chan string, 4), make(chan struct{})
	go func() {
		watchReleases(ctx, tick, func(s string) { said <- s }, func() string { return "axon updated: v1.0.0 -> v1.1.0" })
		close(done)
	}()
	tick <- time.Time{}
	tick <- time.Time{} // the first check is over once the second tick is taken
	cancel()
	<-done
	if len(said) != 0 {
		t.Fatalf("announced the running version: %q", <-said)
	}

	tag.Store("v1.1.0")
	ctx, cancel = context.WithCancel(context.Background())
	done = make(chan struct{})
	go func() {
		watchReleases(ctx, tick, func(s string) { said <- s }, func() string { return "axon updated: v1.0.0 -> v1.1.0" })
		close(done)
	}()
	for range 3 {
		tick <- time.Time{}
	}
	cancel()
	<-done
	if len(said) != 1 {
		t.Fatalf("said %d times, want once", len(said))
	}
	if s := <-said; !strings.Contains(s, "v1.1.0") {
		t.Errorf("said %q", s)
	}
}

const version0 = "v1.0.0"
