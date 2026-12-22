package main

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/atakang7/axon/v2/internal/feedback"
	"github.com/atakang7/axon/v2/internal/push"
)

// callGrace is how long the computer has to tell the news first.
var callGrace = time.Minute

// remoteNews is the news for a place away from the computer. It counts those
// places, so they don't take each other for somebody at the computer.
type remoteNews struct {
	feedback.Local
	places *atomic.Int32
}

func (n remoteNews) Listen(ctx context.Context, each func(feedback.News)) {
	n.places.Add(1)
	defer n.places.Add(-1)
	n.Local.Listen(ctx, each)
}

// callPhones tells the user's phones the news they did not get at the computer.
// Until there is a phone, it does nothing.
func callPhones(ctx context.Context, phones *push.Devices, added <-chan struct{}, news remoteNews, away func() bool) {
	for !phones.Any() {
		select {
		case <-ctx.Done():
			return
		case <-added:
		}
	}
	news.Listen(ctx, func(n feedback.News) {
		go func() {
			for end := time.Now().Add(callGrace); !away() && time.Now().Before(end); {
				select {
				case <-ctx.Done():
					return
				case <-time.After(callGrace / 30):
				}
			}
			if !phones.Any() || !news.Claim(ctx, n.ID) {
				return
			}
			title := "Axon"
			if n.Project != "" {
				title = n.Project
			}
			phones.Send(ctx, push.Message{Title: title, Body: n.Line, Open: "/board"})
		}()
	})
}
