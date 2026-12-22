package cycle

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
)

// Two wishes that are both checked, in one folder: the second one starts when
// the first is right, not between its rounds.
func TestCheckedWorkInOneFolderIsNotMixed(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	fails := 1
	mgr := control.NewManager("m", func(_ context.Context, s control.SpawnSpec, _ string) (control.WorkerHandle, error) {
		return funcWorker(func(said string) (string, error) {
			mu.Lock()
			defer mu.Unlock()
			job := "red"
			if strings.Contains(said, "blue") {
				job = "blue"
			}
			if s.Role != RoleVerifier {
				seen = append(seen, job)
				return "built " + job, nil
			}
			seen = append(seen, job+" checked")
			if fails > 0 {
				fails--
				return "VERDICT: FAIL\nred is missing", nil
			}
			return "VERDICT: PASS", nil
		}), nil
	})
	eng := NewEngine(mgr, nil, &slowDisk{})
	eng.pollDur = time.Millisecond
	mgr.SetChecked(eng.Start, eng.GoOn, eng.Working)
	defer mgr.Stop(context.Background(), "all")
	dir := t.TempDir()
	for _, job := range []string{"red", "blue"} {
		if _, err := mgr.Spawn(context.Background(), control.SpawnSpec{Name: job, Cwd: dir, InitialPrompt: "make it " + job, Check: &control.Check{}}); err != nil {
			t.Fatal(err)
		}
		if job == "red" {
			eventually(t, "a start", func() bool { mu.Lock(); defer mu.Unlock(); return len(seen) > 0 })
		}
	}
	eventually(t, "an end", func() bool { return eng.Running() == 0 })
	mu.Lock()
	defer mu.Unlock()
	if got := strings.Join(seen, ", "); got != "red, red checked, red, red checked, blue, blue checked" {
		t.Errorf("%s", got)
	}
}
