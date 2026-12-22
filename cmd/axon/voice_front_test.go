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

// at is a machine of the user's that others can ask, with a voice that hears.
func at(t *testing.T, d handDesk, hears, own bool) string {
	srv := httptest.NewServer(hands{d, &together.Group{Allow: func(*http.Request) bool { return own }}, func() bool { return hears }})
	t.Cleanup(srv.Close)
	return srv.URL
}

func from(d handDesk, hears bool, other string) hands {
	return hands{d, &together.Group{Others: func(context.Context) []together.Machine {
		return []together.Machine{{Name: "lab", BaseURL: other}, {Name: "off", BaseURL: "http://127.0.0.1:1"}}
	}}, func() bool { return hears }}
}

var errBlind = errors.New("cannot tell")

func TestTheHandIsWhereTheUserWasLast(t *testing.T) {
	t.Setenv("AXON_ENV_LISTEN", "127.0.0.1:1")
	for name, x := range map[string]struct {
		here, there   handDesk
		stranger      bool
		title, onThat string
	}{
		"the other was touched last":                          {here: handDesk{title: "a", idle: time.Hour}, there: handDesk{title: "b", idle: time.Minute}, title: "b", onThat: "lab"},
		"this one was touched last":                           {here: handDesk{title: "a", idle: time.Minute}, there: handDesk{title: "b", idle: time.Hour}, title: "a"},
		"one that can tell wins":                              {here: handDesk{title: "a", err: errBlind}, there: handDesk{title: "b", idle: time.Hour}, title: "b", onThat: "lab"},
		"one that cannot still counts":                        {here: handDesk{title: "a", err: errBlind}, there: handDesk{err: errBlind}, title: "a"},
		"a private window is nothing, not the next machine's": {here: handDesk{title: "a", idle: time.Hour}, there: handDesk{title: "x - Private Browsing", idle: time.Minute}, onThat: "lab"},
		"strangers are told nothing":                          {here: handDesk{title: "a", idle: time.Hour}, there: handDesk{title: "b", idle: time.Minute}, stranger: true, title: "a"},
	} {
		t.Run(name, func(t *testing.T) {
			f := from(x.here, false, at(t, x.there, false, !x.stranger)).last(context.Background())
			if f.Title != x.title || f.Machine != x.onThat {
				t.Errorf("got %q on %q", f.Title, f.Machine)
			}
		})
	}
}

// A result is told once, at the machine the user is at, and on the phone only
// when they are at none.
func TestAResultIsToldWhereTheHandIs(t *testing.T) {
	t.Setenv("AXON_ENV_LISTEN", "127.0.0.1:1")
	now, before, gone := handDesk{idle: time.Second}, handDesk{idle: time.Minute}, handDesk{idle: time.Hour}
	for name, x := range map[string]struct {
		here, there      handDesk
		quiet, thatQuiet bool // no voice there
		told, away       bool
	}{
		"at this one":                             {here: now, there: before, told: true},
		"moved to the other":                      {here: before, there: now},
		"at the other, which has no voice":        {here: before, there: now, thatQuiet: true, told: true},
		"at the other, this one long left":        {here: gone, there: now},
		"at neither":                              {here: gone, there: gone, away: true},
		"at one without a voice, the other left":  {here: now, there: gone, quiet: true, away: true},
		"a desktop that cannot tell still speaks": {here: handDesk{err: errBlind}, there: gone, told: true},
	} {
		t.Run(name, func(t *testing.T) {
			h := from(x.here, !x.quiet, at(t, x.there, !x.thatQuiet, true))
			if got := h.toldHere(context.Background()); got != x.told {
				t.Errorf("told here: %v", got)
			}
			if got := h.away(); got != x.away {
				t.Errorf("away: %v", got)
			}
		})
	}
}
