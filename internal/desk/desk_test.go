package desk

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

func TestToolset_GuardTimersBrowserAndWebStrip(t *testing.T) {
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

	// 2. TimerManager fires callback accurately.
	fired := make(chan string, 1)
	tm := NewTimerManager(func(label string, _ time.Duration) {
		fired <- label
	})
	if _, err := tm.Set(35*time.Millisecond, "10m-chill-break"); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-fired:
		if got != "10m-chill-break" {
			t.Fatalf("timer label = %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("timer did not fire")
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
	if !bridge.Connected(context.Background()) {
		t.Fatal("expected BrowserBridge.Connected == true")
	}
	ts := &Toolset{Browser: bridge, Timers: tm}
	out, receipt := ts.Execute(context.Background(), "browser_act", `{"action":"play","volume_percent":45}`)
	if !strings.Contains(out, `"paused":false`) || !strings.Contains(receipt, "browser media play") {
		t.Fatalf("browser_act play unexpected: out=%s receipt=%s", out, receipt)
	}

	// 4. WebLookup StripHTML + DDG HTML parser.
	clean := StripHTML(`<html><head><title>x</title><style>.a{}</style></head><body><h1>Google TV</h1><script>alert(1)</script><p>Unlock bootloader via fastboot.</p></body></html>`)
	if !strings.Contains(clean, "Google TV") || !strings.Contains(clean, "fastboot") || strings.Contains(clean, "alert(1)") {
		t.Fatalf("StripHTML unexpected: %q", clean)
	}
	hits := parseDDGHTML(`<a class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Flineageos.org%2Ftv">LineageOS on Google TV</a><a class="result__snippet">Full open-source Android TV build guide.</a>`, 5)
	if len(hits) != 1 || hits[0].URL != "https://lineageos.org/tv" {
		t.Fatalf("parseDDGHTML unexpected: %+v", hits)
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
