package feedback

import (
	"context"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
)

// lateReply is at work on a reply until let is closed.
type lateReply struct {
	Mesh
	began, let chan struct{}
}

func (l lateReply) Reply(context.Context, string, string, control.CardReply) (control.WorkCard, error) {
	close(l.began)
	<-l.let
	return control.WorkCard{}, nil
}

// Once Follow has returned nothing of it writes any more.
func TestFollowEndsWithWhatItHandsOver(t *testing.T) {
	_, mesh, card := awayPair(t)
	work := lateReply{mesh, make(chan struct{}), make(chan struct{})}
	r := New(work)
	if err := r.wait(waiting{Card: card, Reply: control.CardReply{Text: "make it red", Key: "k"}, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	ended := make(chan struct{})
	go func() { defer close(ended); mesh.Follow(ctx, r) }()
	select {
	case <-work.began:
	case <-time.After(10 * time.Second):
		t.Fatal("it was never handed over")
	}
	stop()
	select {
	case <-ended:
		t.Error("it ended while words were being handed over")
	case <-time.After(300 * time.Millisecond):
	}
	close(work.let)
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("it never ended")
	}
}
