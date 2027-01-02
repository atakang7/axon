package pchelper

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestQuickExecSaysWhenItRanOutOfTime(t *testing.T) {
	real := quickLimit
	defer func() { quickLimit = real }()
	quickLimit = 200 * time.Millisecond
	wait := "sleep 5"
	if runtime.GOOS == "windows" {
		wait = "Start-Sleep 5"
	}
	res, err := QuickExec(context.Background(), wait, "", false)
	if err == nil || !strings.Contains(err.Error(), "exceeded") || res.ExitCode != -1 {
		t.Fatalf("a stopped command looked finished: %+v, %v", res, err)
	}
}

func TestCommandsAreGuardedAndChromePlays(t *testing.T) {
	// 1. Destructive command guard blocks rm -rf / Remove-Item -Recurse / shutdown without confirmation.
	for _, bad := range []string{
		"rm -rf /tmp/foo",
		"Remove-Item C:\\temp\\x -Recurse -Force",
		"Stop-Computer -Force",
		"git reset --hard HEAD~3",
	} {
		if !IsDestructiveCommand(bad) {
			t.Fatalf("expected IsDestructiveCommand(%q) == true", bad)
		}
		if _, err := QuickExec(context.Background(), bad, "", false); err == nil {
			t.Fatalf("expected QuickExec to block %q", bad)
		}
	}

	// Safe inspection command runs cleanly. A cold CI machine can need longer
	// than the real limit just to start PowerShell.
	real := quickLimit
	defer func() { quickLimit = real }()
	quickLimit = time.Minute
	res, err := QuickExec(context.Background(), "Write-Output 'desk-ok'", "", false)
	if runtime.GOOS == "windows" {
		if err != nil || !strings.Contains(res.Output, "desk-ok") {
			t.Fatalf("QuickExec safe command failed: (%+v, %v)", res, err)
		}
	}

	// 3. BrowserBridge routes commands & media inspection through Chrome Hub protocol.
	hubMux := http.NewServeMux()
	hubMux.HandleFunc("GET /status", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true,"extensionConnected":true}`))
	})
	hubMux.HandleFunc("POST /call", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Command string         `json:"command"`
			Params  map[string]any `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Command == "evaluate_script" {
			_, _ = w.Write([]byte(`{"ok":true,"result":{"found":true,"paused":false,"volume_percent":45,"title":"Supermix - YouTube Music"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":[{"id":7,"title":"YouTube Music"}]}`))
	})

	bridge := &BrowserBridge{
		HubURL: "http://chrome.hub",
		HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			hubMux.ServeHTTP(rec, r)
			return rec.Result(), nil
		})},
	}
	h := &Helper{Browser: bridge}
	out, receipt := h.Do(context.Background(), "browser_act", `{"action":"play","volume_percent":45}`)
	if !strings.Contains(out, `"paused":false`) || !strings.Contains(receipt, "browser media play") {
		t.Fatalf("browser_act play unexpected: out=%s receipt=%s", out, receipt)
	}
}

func TestWindowsNativeAudioAndScreenCapture(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows only")
	}
	// WASAPI audio status check (non-mutating: only reads current volume & hardware peak).
	aud := NewPlatformAudio()
	st, err := aud.Status()
	if err != nil {
		t.Logf("WASAPI endpoint not attached in headless session (ok): %v", err)
	} else if st.VolumePercent < 0 || st.VolumePercent > 100 {
		t.Fatalf("invalid WASAPI VolumePercent: %+v", st)
	}

	// Native Win32 window enumeration + fast GDI screen capture.
	desk := NewPlatformDesktop()
	if _, err := desk.ListWindows(); err != nil {
		t.Fatalf("ListWindows: %v", err)
	}
	shotPath, err := desk.CaptureScreenPNG("")
	if err != nil {
		t.Logf("CaptureScreenPNG skipped in session-0 headless desktop: %v", err)
		return
	}
	defer os.Remove(shotPath)
	fi, err := os.Stat(shotPath)
	if err != nil || fi.Size() < 100 {
		t.Fatalf("captured PNG invalid: fi=%+v err=%v", fi, err)
	}
}

func TestDangerousCommandsNeedAYes(t *testing.T) {
	for _, bad := range []string{
		"format c:", "format D: /q", "rm -fr build", "rm -r -f build", "rm -Rf /", "rm --recursive x", "rmdir /s /q x", "del /q /s x",
		"ri x -r -fo", "Remove-Item x -Rec", "Format-Volume -DriveLetter D", "Clear-Disk 1", "mkfs.ext4 /dev/sda1",
		"dd if=/dev/zero of=/dev/sda", "git push --force", "git push -f origin main", "git clean -xfd", "reboot", "sudo poweroff",
	} {
		if !IsDestructiveCommand(bad) {
			t.Errorf("%q would run without asking", bad)
		}
	}
	for _, fine := range []string{
		"Get-Process | Format-Table Name", "Get-Date -Format HH:mm", "git status", "git push", "ls -r", "dir /s", "docker ps --format json",
		"git log --format=%h", "rm old.txt", "Get-ChildItem -Recurse", "git push origin fix-form", "systeminfo",
	} {
		if IsDestructiveCommand(fine) {
			t.Errorf("%q needs no asking", fine)
		}
	}
}

func TestLongOutputIsCutBetweenLetters(t *testing.T) {
	if got := clipOut("a" + strings.Repeat("ğ", 4000)); !utf8.ValidString(got) {
		t.Error("cut inside a letter")
	}
}

func TestALocalAddressOpensWithoutACertificate(t *testing.T) {
	for address, want := range map[string]string{
		"localhost:4322": "http://", "127.0.0.1:80/x": "http://", "192.168.1.5": "http://", "[::1]:3000": "http://",
		"tv.local/setup": "http://", "example.com": "https://", "8.8.8.8": "https://", "localhost.example.com": "https://",
	} {
		if got := schemeFor(address); got != want {
			t.Errorf("%s opens with %s", address, got)
		}
	}
}

func TestOldPicturesOfTheScreenAreRemoved(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	t.Setenv("TMP", dir)
	old, err := shotPath("")
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	fresh, _ := shotPath("")
	if _, err := shotPath(""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); err == nil {
		t.Error("the old one is still there")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Error("the one just taken is gone")
	}
}
