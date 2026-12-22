package proctree

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestTheNextLifeEndsWhatTheLastLeftRunning(t *testing.T) {
	file := filepath.Join(t.TempDir(), "running.json")
	last := Reopen(file)
	left, beat := start(t, context.Background(), "parent")
	other, theirs := start(t, context.Background(), "parent")
	if left.Start() != nil || other.Start() != nil {
		t.Fatal("could not start")
	}
	defer Kill(other)
	gone := make(chan error, 1)
	go func() { gone <- left.Wait() }()
	last.Add(left.Process.Pid)
	last.Add(other.Process.Pid)
	last.runs[other.Process.Pid] = "long ago" // its number was someone else's
	last.save()
	for i := 0; i < 500 && (size(beat) == 0 || size(theirs) == 0); i++ {
		time.Sleep(10 * time.Millisecond)
	}

	Reopen(file)
	select {
	case <-gone:
	case <-time.After(5 * time.Second):
		t.Fatal("it still runs")
	}
	was, before := size(beat), size(theirs)
	time.Sleep(300 * time.Millisecond)
	if size(beat) != was {
		t.Error("what it started still runs")
	}
	if size(theirs) == before {
		t.Error("a stranger with the same number was ended")
	}
}

func TestAFinishedProgramLeavesTheList(t *testing.T) {
	file := filepath.Join(t.TempDir(), "running.json")
	l := Reopen(file)
	cmd, _ := start(t, context.Background(), "leaves")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := l.Add(cmd.Process.Pid)
	if len(l.runs) != 1 {
		t.Error("it is not on the list")
	}
	_ = cmd.Wait()
	done()
	if len(l.runs) != 0 {
		t.Error("it is still on the list")
	}
	(*List)(nil).Add(1)()
}
