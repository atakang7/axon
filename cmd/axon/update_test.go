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
	"testing"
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
		t.Fatalf("expected skip of previously failed version, got msg=%q err=%v", msg, err)
	}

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
