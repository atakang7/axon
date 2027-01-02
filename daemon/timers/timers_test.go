package timers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPersistentTimers_RestartSurvivalWallClockSleepAndHTTP(t *testing.T) {
	file := filepath.Join(t.TempDir(), "timers.json")

	var clkMu sync.Mutex
	fakeWall := time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		clkMu.Lock()
		defer clkMu.Unlock()
		return fakeWall
	}
	advanceWall := func(d time.Duration) {
		clkMu.Lock()
		fakeWall = fakeWall.Add(d)
		clkMu.Unlock()
	}

	var fired []string
	var fireMu sync.Mutex
	recordFire := func(label string, _ time.Duration) {
		fireMu.Lock()
		fired = append(fired, label)
		fireMu.Unlock()
	}

	// 1. Set two timers over HTTP ("pasta" 10m, "tea" 3m), then
	// cancel "tea" by natural spoken name ("the tea timer") and simulate a restart!
	pt1 := Open(file, recordFire)
	pt1.Now = nowFn

	call := func(method, url, body string, out any) {
		t.Helper()
		rec := httptest.NewRecorder()
		pt1.ServeHTTP(rec, httptest.NewRequest(method, url, strings.NewReader(body)))
		if err := json.Unmarshal(rec.Body.Bytes(), out); rec.Code != http.StatusOK || err != nil {
			t.Fatalf("%s %s: %d %s", method, url, rec.Code, rec.Body)
		}
	}
	var one Timer
	call("POST", "/v1/timers", `{"duration_ms":600000,"label":"pasta"}`, &one)
	call("POST", "/v1/timers", `{"seconds":180,"label":"tea"}`, &one)
	var all []Timer
	if call("GET", "/v1/timers", "", &all); len(all) != 2 {
		t.Fatalf("%d timers, want 2", len(all))
	}
	var gone struct{ Cancelled int }
	if call("DELETE", "/v1/timers?target=the+tea+timer", "", &gone); gone.Cancelled != 1 {
		t.Fatalf("cancelled %d, want 1", gone.Cancelled)
	}

	// 2. Simulate daemon restart + laptop sleeping 25 minutes past FiresAt
	// (zero real monotonic time elapsed!).
	pt2 := Open(file, recordFire)
	pt2.Now = nowFn
	if got := len(pt2.List()); got != 1 || pt2.List()[0].Label != "pasta" {
		t.Fatalf("reloaded timers after restart = %+v", pt2.List())
	}

	advanceWall(25 * time.Minute)
	pt2.CheckDue()

	fireMu.Lock()
	gotFired := append([]string(nil), fired...)
	fireMu.Unlock()
	if len(gotFired) != 1 || gotFired[0] != "pasta" {
		t.Fatalf("fired after wake = %v, want [pasta]", gotFired)
	}

	// 3. Reopening again after firing must NOT fire a second time!
	pt3 := Open(file, recordFire)
	pt3.Now = nowFn
	pt3.CheckDue()
	fireMu.Lock()
	defer fireMu.Unlock()
	if len(fired) != 1 {
		t.Fatalf("timer fired more than once across crash reload: %v", fired)
	}
}

func TestLine(t *testing.T) {
	for label, want := range map[string]string{"": "Your timer is done.", "timer": "Your timer is done.", "tea": "Time's up: tea."} {
		if got := Line(label); got != want {
			t.Errorf("Line(%q) = %q, want %q", label, got, want)
		}
	}
}
