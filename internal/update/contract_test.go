package update

import (
	"context"
	"errors"
	"math/rand/v2"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestANewReleaseTakesTheOldOnesPlace(t *testing.T) {
	h := newHouse(t)
	found := 0
	h.Found = func() { found++ }
	if r := h.updates(); !strings.Contains(r.Text, "v1.0.0 -> v2.0.0") || found != 1 {
		t.Fatalf("%+v, found %d times", r, found)
	}
	h.stands("the new axon")
	h.tidy()
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(h.Exe); fi.Mode()&0o111 == 0 {
			t.Fatal("it can't be started")
		}
	}
	h.Version = "2.0.0"
	if r, err := h.run(); err != nil || r.Swapped || !strings.Contains(r.Text, "up to date") {
		t.Fatalf("%+v, %v", r, err)
	}
}

func TestOnlyAskingChangesNothing(t *testing.T) {
	h := newHouse(t)
	h.CheckOnly = true
	if r, err := h.run(); err != nil || r.Swapped || !strings.Contains(r.Text, "update available v1.0.0 -> v2.0.0") {
		t.Fatalf("%+v, %v", r, err)
	}
	h.stands("the old axon")
	h.publish("", "")
	if r, err := h.run(); err != nil || !strings.Contains(r.Text, "no published releases") {
		t.Fatalf("%+v, %v", r, err)
	}
}

// Whatever part of the way breaks, the old axon stays and the next check gets
// the release after all.
func TestAnythingThatBreaksOnTheWayIsTriedAgain(t *testing.T) {
	only := func(path string, f func(w http.ResponseWriter)) func(http.ResponseWriter, *http.Request) bool {
		return func(w http.ResponseWriter, r *http.Request) bool {
			if r.URL.Path == path {
				f(w)
			}
			return r.URL.Path == path
		}
	}
	refuses := func(w http.ResponseWriter) { w.WriteHeader(http.StatusBadGateway) }
	hangsUp := func(http.ResponseWriter) { panic(http.ErrAbortHandler) }
	halfway := func(w http.ResponseWriter) {
		w.Header().Set("Content-Length", "12")
		_, _ = w.Write([]byte("the ne"))
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	}
	damaged := func(w http.ResponseWriter) { _, _ = w.Write([]byte("the nXw axon")) }
	stands := func(w http.ResponseWriter) {
		_, _ = w.Write([]byte("the"))
		w.(http.Flusher).Flush()
		time.Sleep(time.Second)
	}
	old := patience
	patience = 200 * time.Millisecond
	defer func() { patience = old }()
	for _, at := range []string{"/latest", "/sums", "/bin"} {
		for name, how := range map[string]func(http.ResponseWriter){"refuses": refuses, "hangs up": hangsUp,
			"halfway": halfway, "damaged": damaged, "stands still": stands} {
			t.Run(at[1:]+" "+name, func(t *testing.T) {
				h := newHouse(t)
				h.answer(only(at, how))
				h.fails("")
				h.stands("the old axon")
				h.tidy()
				h.gone(before(h.Exe))
				h.answer(nil)
				h.updates()
				h.stands("the new axon")
			})
		}
	}
}

// Slow is not stuck: a release that keeps coming is waited for.
func TestASlowLineStillGetsTheRelease(t *testing.T) {
	old := patience
	patience = 400 * time.Millisecond
	defer func() { patience = old }()
	h := newHouse(t)
	h.answer(func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/bin" {
			return false
		}
		for _, b := range []byte("the new axon") {
			_, _ = w.Write([]byte{b})
			w.(http.Flusher).Flush()
			time.Sleep(60 * time.Millisecond)
		}
		return true
	})
	h.updates()
	h.stands("the new axon")
}

func TestAReleaseWithoutItsPartsIsRefused(t *testing.T) {
	for at, why := range map[string]string{"/bin": "has no asset", "/sums": "no checksums.txt"} {
		h := newHouse(t)
		h.none[at] = true
		h.fails(why)
		h.stands("the old axon")
	}
	h := newHouse(t)
	h.sums = "abc other\n"
	h.fails("not listed")
	h.stands("the old axon")
}

func TestAReleaseThatDoesNotRunHereIsSkippedUntilTheNext(t *testing.T) {
	h := newHouse(t)
	h.Try = func(context.Context, string) error { return errors.New("boom") }
	h.fails("does not run here")
	h.stands("the old axon")
	h.tidy()
	h.Try = starts
	if r, err := h.run(); err != nil || r.Swapped || !strings.Contains(r.Text, "skipping v2.0.0") {
		t.Fatalf("%+v, %v", r, err)
	}
	h.publish("v2.0.1", "a better one")
	h.updates()
	h.stands("a better one")
}

func TestForceTakesAReleaseThatFailed(t *testing.T) {
	h := newHouse(t)
	failed(h.State, "v2.0.0")
	h.Force = true
	h.updates()
	h.stands("the new axon")
	if recall(h.State).FailedVersion != "" {
		t.Fatal("still counted as failed")
	}
}

// A computer too busy to start it in time gets it later.
func TestASlowStartIsTriedAgain(t *testing.T) {
	old := firstStart
	firstStart = -time.Second
	h := newHouse(t)
	h.Try = nil
	_, err := h.run()
	firstStart = old
	if !errors.Is(err, ErrSlowStart) {
		t.Fatal(err)
	}
	h.Try = starts
	h.updates()
}

func TestOnlyAnAxonThatStartsRuns(t *testing.T) {
	h := newHouse(t)
	for words, want := range map[string]string{"axon v9.9.9": "", "crash": "-version failed", "hello": "output unexpected"} {
		h.says(h.Exe, words)
		err := Runs(context.Background(), h.Exe)
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: %v", words, err)
		}
	}
	h.put(h.Exe, "no program at all")
	if Runs(context.Background(), h.Exe) == nil {
		t.Error("junk runs")
	}
}

func TestAVersionPickedDuringAnUpdateStays(t *testing.T) {
	h := newHouse(t)
	h.Try = func(context.Context, string) error {
		h.put(h.Exe, "the picked one")
		h.put(h.Exe+".hold", "v1.5.0\n")
		return nil
	}
	h.fails("picked another version")
	h.stands("the picked one")
	if Held(h.Exe) != "1.5.0" {
		t.Fatal("the choice is forgotten")
	}
	// Asked for by the user themselves, an update ends the choice.
	h.Try = starts
	h.updates()
	if Held(h.Exe) != "" {
		t.Fatal("still held")
	}
}

func TestAnOlderReleaseNeverReplacesANewerOne(t *testing.T) {
	h := newHouse(t)
	h.says(h.Exe, "axon v3.0.0")
	if r := h.updates(); !strings.Contains(r.Text, "v3.0.0") || h.served["/bin"] != 0 {
		t.Fatalf("%+v, downloaded %d times", r, h.served["/bin"])
	}
	// The same, when the newer one comes in while the older is on its way.
	h.put(h.Exe+".says", "axon v1.0.0")
	h.Try = func(context.Context, string) error { h.put(h.Exe+".says", "axon v3.0.0"); return nil }
	if r := h.updates(); !strings.Contains(r.Text, "v3.0.0 is already") {
		t.Fatalf("%+v", r)
	}
	if v := versionOf(context.Background(), h.Exe); v != "v3.0.0" {
		t.Fatalf("there stands %s", v)
	}
	h.tidy()
}

func TestManyUpdatingAtOnceGiveOneWholeProgram(t *testing.T) {
	h := newHouse(t)
	h.says(h.Exe, "axon v1.0.0")
	h.Try = func(context.Context, string) error { h.put(h.Exe+".says", "axon v2.0.0"); return nil }
	b, _ := os.ReadFile(h.Exe)
	h.publish("v2.0.0", string(b))
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if r, err := h.run(); err != nil || !r.Swapped {
				t.Errorf("%+v, %v", r, err)
			}
		})
	}
	wg.Wait()
	if n := h.served["/bin"]; n != 1 {
		t.Errorf("downloaded %d times", n)
	}
	h.stands(string(b))
	h.tidy()
}

func TestWaitingForAnotherUpdateCanBeStopped(t *testing.T) {
	h := newHouse(t)
	free, err := alone(context.Background(), h.Exe)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := Run(ctx, h.Options); err == nil || !strings.Contains(err.Error(), "another axon is updating it") {
		t.Fatal(err)
	}
	free()
	h.updates()
}

// Killed at any moment, an update leaves a whole program, and the next one
// works.
func TestAnUpdateKilledAnywhereLeavesAWholeProgram(t *testing.T) {
	self, _ := os.Executable()
	h := newHouse(t)
	old, next := strings.Repeat("the old axon\n", 200_000), strings.Repeat("the new axon\n", 200_000)
	h.publish("v2.0.0", next)
	env := append(os.Environ(), "AXON_TEST_PLAY=updater", "AXON_TEST_URL="+h.URL, "AXON_TEST_EXE="+h.Exe, "AXON_TEST_FORCE=1")
	whole := func() *exec.Cmd { c := exec.Command(self); c.Env = env; return c }
	h.put(h.Exe, old)
	began := time.Now()
	if out, err := whole().CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	took := time.Since(began)
	h.stands(next)
	rounds := 40
	if testing.Short() {
		rounds = 8
	}
	killed := 0
	for range rounds {
		h.put(h.Exe, old)
		_ = os.Remove(before(h.Exe))
		c := whole()
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Duration(rand.Int64N(int64(took) + int64(took)/10 + 1)))
		_ = c.Process.Kill()
		if c.Wait() != nil {
			killed++
		}
		Mend(h.Exe)
		b, err := os.ReadFile(h.Exe)
		if err != nil || string(b) != old && string(b) != next {
			t.Fatalf("half a program: %d bytes, %v", len(b), err)
		}
		if b, err := os.ReadFile(before(h.Exe)); err == nil && string(b) != old {
			t.Fatalf("half a program to go back to: %d bytes", len(b))
		}
	}
	t.Logf("killed %d of %d halfway", killed, rounds)
	h.Try = starts
	h.Force = true
	h.updates()
	h.stands(next)
}

func TestAPlaceThatCantBeWrittenIsSaidAndLeftAlone(t *testing.T) {
	h := newHouse(t)
	if err := os.Mkdir(h.Exe+".lock", 0o755); err != nil {
		t.Fatal(err)
	}
	h.fails("update: ")
	h.stands("the old axon")
	h.Exe = filepath.Join(filepath.Dir(h.Exe), "missing", "axon")
	h.fails("update: ")
}

func TestAnUnwritableMemoryDoesNotStopAnUpdate(t *testing.T) {
	h := newHouse(t)
	h.put(filepath.Dir(h.State), "a file where its folder should be")
	h.updates()
	h.stands("the new axon")
}

func TestASwapThatFailsKeepsWhatIsThere(t *testing.T) {
	h := newHouse(t)
	h.Try = func(_ context.Context, p string) error { return os.Remove(p) }
	h.fails("swap binary")
	h.stands("the old axon")
	h.gone(before(h.Exe))
	if recall(h.State).LastCheck.IsZero() {
		t.Error("the check is not remembered")
	}
}

func TestSwapWorksWhileTheOldOneIsHeld(t *testing.T) {
	h := newHouse(t)
	// A leftover that can't be removed must not be in the way.
	if err := os.MkdirAll(filepath.Join(h.Exe+".old", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	h.updates()
	h.stands("the new axon")
}

func TestARunningProgramIsReplaced(t *testing.T) {
	h := newHouse(t)
	self, _ := os.Executable()
	b, _ := os.ReadFile(self)
	h.put(h.Exe, string(b))
	c := exec.Command(h.Exe, "-test.run", "TestSleeper")
	c.Env = append(os.Environ(), "AXON_TEST_SLEEP=1")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	h.updates()
	h.stands("the new axon")
	_ = c.Process.Kill()
	_ = c.Wait()
	time.Sleep(100 * time.Millisecond)
	Clean(h.Exe)
	h.tidy()
}

func TestSleeper(t *testing.T) {
	if os.Getenv("AXON_TEST_SLEEP") != "" {
		time.Sleep(time.Minute)
	}
}

func TestBackFromAReleaseThatDoesNotWork(t *testing.T) {
	h := newHouse(t)
	h.updates()
	if !Begin(h.Exe).New() {
		t.Fatal("a new release is not on trial")
	}
	bad, err := Back(context.Background(), h.Exe, h.State)
	if err != nil || bad != "v2.0.0" {
		t.Fatalf("%q, %v", bad, err)
	}
	h.stands("the old axon")
	h.tidy()
	if r, err := h.run(); err != nil || r.Swapped {
		t.Fatalf("took it again: %+v, %v", r, err)
	}
	if _, err := Back(context.Background(), h.Exe, h.State); !errors.Is(err, ErrNoWayBack) {
		t.Fatal(err)
	}
	if Begin(h.Exe).New() {
		t.Fatal("the old one is on trial")
	}
}

func TestTheWayBackLeadsToTheLastOneThatWorked(t *testing.T) {
	h := newHouse(t)
	h.updates()
	first := Begin(h.Exe)
	h.publish("v3.0.0", "the third axon")
	h.Version = "v2.0.0"
	h.updates()
	first.Passed() // says nothing about the third
	if _, err := Back(context.Background(), h.Exe, h.State); err != nil {
		t.Fatal(err)
	}
	h.stands("the old axon")

	h.publish("v4.0.0", "the fourth axon")
	h.updates()
	Begin(h.Exe).Passed()
	if Begin(h.Exe).New() {
		t.Fatal("still on trial")
	}
	h.gone(before(h.Exe))
}

func TestAPickedVersionIsNotOnTrial(t *testing.T) {
	h := newHouse(t)
	h.updates()
	h.put(h.Exe+".hold", "v1.5.0")
	if Begin(h.Exe).New() {
		t.Fatal("it would be taken away")
	}
}

func TestMendPutsTheNewestProgramBack(t *testing.T) {
	h := newHouse(t)
	Mend(h.Exe)
	h.stands("the old axon")
	past := time.Now().Add(-time.Hour)
	h.put(h.Exe+".old.1", "older")
	_ = os.Chtimes(h.Exe+".old.1", past, past)
	if err := os.Rename(h.Exe, h.Exe+".old"); err != nil {
		t.Fatal(err)
	}
	Mend(h.Exe)
	h.stands("the old axon")
	Clean(h.Exe)
	h.tidy()
	_ = os.Remove(h.Exe)
	Mend(h.Exe) // nothing to put there
	h.gone(h.Exe)
}

func TestCleanLeavesWhatIsStillNeeded(t *testing.T) {
	h := newHouse(t)
	past := time.Now().Add(-48 * time.Hour)
	h.put(h.Exe+".new.1", "x")
	h.put(h.Exe+".new.2", "x")
	h.put(before(h.Exe), "x")
	_ = os.Chtimes(h.Exe+".new.1", past, past)
	Clean(h.Exe)
	h.gone(h.Exe + ".new.1")
	for _, p := range []string{h.Exe + ".new.2", before(h.Exe)} {
		if _, err := os.Stat(p); err != nil {
			t.Error(err)
		}
	}
	_ = os.Chtimes(before(h.Exe), past, past)
	Clean(h.Exe)
	h.gone(before(h.Exe))
	h.stands("the old axon")
}

func TestTheReleasePageNamesTheFiles(t *testing.T) {
	h := newHouse(t)
	h.answer(func(w http.ResponseWriter, r *http.Request) bool {
		name := Asset(runtime.GOOS, runtime.GOARCH)
		switch r.URL.Path {
		case "/releases/latest":
			http.Redirect(w, r, "/releases/tag/v2.0.0", http.StatusFound)
		case "/releases/tag/v2.0.0":
		case "/releases/download/v2.0.0/" + name:
			_, _ = w.Write(h.bin)
		case "/releases/download/v2.0.0/checksums.txt":
			_, _ = w.Write([]byte(h.sums))
		default:
			http.NotFound(w, r)
		}
		return true
	})
	h.URL = h.srv.URL + "/releases/latest"
	if tag, err := Latest(context.Background(), http.DefaultClient, h.URL); err != nil || tag != "v2.0.0" {
		t.Fatal(tag, err)
	}
	h.updates()
	h.stands("the new axon")
}

func TestOlder(t *testing.T) {
	for _, c := range []struct {
		cur, rel string
		want     bool
	}{
		{"v2.17.18", "v2.17.19", true},
		{"v2.17.9", "v2.17.10", true},
		{"v2.17.19", "v2.17.19", false},
		{"v2.17.20", "v2.17.19", false},
		{"v3.0.0", "v2.17.19", false},
		{"v2.17.19+dirty", "v2.17.19", false},
		// Built from main: up to the next release, never back to the last one.
		{"v2.17.19-0.20261213183611-bff4a7cfae55", "v2.17.18", false},
		{"v2.17.19-0.20261213183611-bff4a7cfae55", "v2.17.19", true},
		{"v2.17.19-0.20261213183611-bff4a7cfae55+dirty", "v2.17.19", true},
		{"dev", "v2.17.19", true},
	} {
		if got := Older(c.cur, c.rel); got != c.want {
			t.Errorf("Older(%q, %q) = %v", c.cur, c.rel, got)
		}
	}
}
