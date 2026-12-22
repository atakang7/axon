package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/desk"
	"github.com/atakang7/axon/v2/internal/together"
)

type handDesk struct {
	desk.DesktopController
	title string
	idle  time.Duration
	err   error
}

func (d handDesk) IdleFor() (time.Duration, error) { return d.idle, d.err }
func (d handDesk) ListWindows() ([]desk.WindowInfo, error) {
	if d.title == "" {
		return nil, nil
	}
	return []desk.WindowInfo{{Title: d.title, Active: true}}, nil
}

func TestTheHandIsWhereTheUserWasLast(t *testing.T) {
	t.Setenv("AXON_ENV_LISTEN", "127.0.0.1:1")
	at := func(d handDesk, own bool) string {
		srv := httptest.NewServer(serveHand(d, func(*http.Request) bool { return own }))
		t.Cleanup(srv.Close)
		return srv.URL
	}
	blind := errors.New("cannot tell")
	for name, x := range map[string]struct {
		here, there   handDesk
		stranger      bool
		title, onThat string
	}{
		"the other was touched last":                          {here: handDesk{title: "a", idle: time.Hour}, there: handDesk{title: "b", idle: time.Minute}, title: "b", onThat: "lab"},
		"this one was touched last":                           {here: handDesk{title: "a", idle: time.Minute}, there: handDesk{title: "b", idle: time.Hour}, title: "a"},
		"one that can tell wins":                              {here: handDesk{title: "a", err: blind}, there: handDesk{title: "b", idle: time.Hour}, title: "b", onThat: "lab"},
		"one that cannot still counts":                        {here: handDesk{title: "a", err: blind}, there: handDesk{err: blind}, title: "a"},
		"a private window is nothing, not the next machine's": {here: handDesk{title: "a", idle: time.Hour}, there: handDesk{title: "x - Private Browsing", idle: time.Minute}, onThat: "lab"},
		"strangers are told nothing":                          {here: handDesk{title: "a", idle: time.Hour}, there: handDesk{title: "b", idle: time.Minute}, stranger: true, title: "a"},
	} {
		t.Run(name, func(t *testing.T) {
			url := at(x.there, !x.stranger)
			g := &together.Group{Others: func(context.Context) []together.Machine {
				return []together.Machine{{Name: "lab", BaseURL: url}, {Name: "off", BaseURL: "http://127.0.0.1:1"}}
			}}
			if f := lastHand(context.Background(), x.here, g); f.Title != x.title || f.Machine != x.onThat {
				t.Errorf("got %q on %q", f.Title, f.Machine)
			}
		})
	}
}
