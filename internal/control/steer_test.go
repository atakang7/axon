package control

import (
	"context"
	"testing"
	"time"
)

type deaf struct{ hearing }

func (d deaf) Step(ctx context.Context, said string, _ func(string)) (string, error) {
	if said == "new" {
		return d.hearing.Step(ctx, said, nil)
	}
	<-ctx.Done()
	return "", ctx.Err()
}

// "No, do this instead" counts from the first instant, also when the worker
// has not heard of the first work yet.
func TestAChangeOfMindCountsBeforeTheWorkerHeardOfTheWork(t *testing.T) {
	ctx := context.Background()
	h := deaf{hearing{make(chan string, 1)}}
	m := NewManager("pc", func(context.Context, SpawnSpec, string) (WorkerHandle, error) { return h, nil })
	defer m.Stop(ctx, "all")
	about, goOn := make(chan bool, 9), make(chan bool)
	m.SetKnown(func() string { about <- true; <-goOn; return "" })
	a, err := m.Spawn(ctx, SpawnSpec{Name: "a", InitialPrompt: "old"})
	if err != nil {
		t.Fatal(err)
	}
	<-about // to tell the worker
	res, err := m.Send(ctx, a.ID, SendRequest{Prompt: "new", Mode: ModeSteer})
	close(goOn)
	if err != nil || !res.Interrupted {
		t.Fatalf("%+v %v", res, err)
	}
	select {
	case <-h.heard:
	case <-time.After(5 * time.Second):
		t.Fatal("the old work goes on")
	}
}
