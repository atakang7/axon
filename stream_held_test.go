package axon

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/stream"
)

func TestWhatIsSaidWhileAnotherProgramHoldsTheMemoryIsKept(t *testing.T) {
	file := filepath.Join(t.TempDir(), "stream")
	if err := stream.Open(file).Say("fact/tea", "drinks tea"); err != nil {
		t.Fatal(err)
	}
	for _, held := range []string{file, file + ".lock"} {
		s := stream.Open(file)
		release := holdFile(t, held)
		time.AfterFunc(100*time.Millisecond, release)
		if err := s.Say("fact/"+filepath.Base(held), "is kept"); err != nil {
			t.Errorf("said while %s was held: %v", filepath.Base(held), err)
		}
		var tea, now string
		again := stream.Open(file)
		if !again.Get("fact/tea", &tea) || !again.Get("fact/"+filepath.Base(held), &now) {
			t.Errorf("after %s was held Axon knows %q and %q", filepath.Base(held), tea, now)
		}
	}
}

func TestAMemoryThatStaysClosedIsWaitedForOnce(t *testing.T) {
	file := filepath.Join(t.TempDir(), "stream")
	if err := stream.Open(file).Say("fact/tea", "drinks tea"); err != nil {
		t.Fatal(err)
	}
	s := stream.Open(file)
	release := holdFile(t, file)
	open := false
	defer func() {
		if !open {
			release()
		}
	}()
	if s.Say("fact/a", "x") == nil {
		t.Fatal("it said it was kept")
	}
	start := time.Now()
	for range 20 {
		if s.Say("fact/a", "x") == nil {
			t.Fatal("it said it was kept")
		}
	}
	if took := time.Since(start); took > 1500*time.Millisecond {
		t.Fatalf("20 more tries took %v", took)
	}
	release()
	open = true
	if err := s.Say("fact/a", "x"); err != nil {
		t.Fatal(err)
	}
}
