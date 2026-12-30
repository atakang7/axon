package desk

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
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

	// 1. Set two timers via RemoteTimers over HTTP ("pasta" 10m, "tea" 3m), then
	// cancel "tea" by natural spoken name ("the tea timer") and simulate a restart!
	pt1 := NewPersistentTimers(file, recordFire)
	pt1.Now = nowFn

	remote := &RemoteTimers{
		BaseURL: "http://daemon.local",
		HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			pt1.ServeHTTP(rec, r)
			return rec.Result(), nil
		})},
	}

	if _, err := remote.Set(10*time.Minute, "pasta"); err != nil {
		t.Fatalf("remote.Set pasta: %v", err)
	}
	if _, err := remote.Set(3*time.Minute, "tea"); err != nil {
		t.Fatalf("remote.Set tea: %v", err)
	}
	if got := len(remote.List()); got != 2 {
		t.Fatalf("remote.List() = %d, want 2", got)
	}
	if n := remote.Cancel("the tea timer"); n != 1 {
		t.Fatalf("remote.Cancel('the tea timer') = %d, want 1", n)
	}

	// 2. Simulate daemon restart + laptop sleeping 25 minutes past FiresAt
	// (zero real monotonic time elapsed!).
	pt2 := NewPersistentTimers(file, recordFire)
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
	pt3 := NewPersistentTimers(file, recordFire)
	pt3.Now = nowFn
	pt3.CheckDue()
	fireMu.Lock()
	defer fireMu.Unlock()
	if len(fired) != 1 {
		t.Fatalf("timer fired more than once across crash reload: %v", fired)
	}
}
