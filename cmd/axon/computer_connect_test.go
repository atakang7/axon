package main

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/node"
)

// The user hears each step once, in order, and nothing after the last.
func TestConnectingAComputerSaysOnlyTheNextStep(t *testing.T) {
	was := joinEvery
	joinEvery = time.Millisecond
	t.Cleanup(func() { joinEvery = was })
	laptop := node.Device{Name: "laptop", Online: true, IPs: []string{"fd::1", "100.64.0.2"}}
	mobile := node.Device{Name: "mobile", Phone: true, Online: true, IPs: []string{"100.64.0.3"}}
	type world struct {
		own   node.Own
		err   error
		axons map[string]string
	}
	worlds := []world{
		{own: node.Own{Next: "install it", Page: "http://get"}, err: errors.New("missing")},
		{own: node.Own{Next: "sign in", Page: "http://in"}},
		{own: node.Own{Ready: true, Next: "now the other", Devices: []node.Device{mobile}}},
		{own: node.Own{Ready: true, Next: "now the other", Devices: []node.Device{mobile, laptop}}, axons: map[string]string{"10.0.0.9": "a colleague"}},
		{own: node.Own{Ready: true, Devices: []node.Device{mobile, laptop}}, axons: map[string]string{"100.64.0.2": "laptop"}},
	}
	var mu sync.Mutex
	looks := 0
	now := func() world { return worlds[min(looks/3, len(worlds)-1)] } // each lasts for some looks
	var said, opened []string
	j := joiner{
		own: func(context.Context) (node.Own, error) {
			mu.Lock()
			defer mu.Unlock()
			w := now()
			return w.own, w.err
		},
		axons: func() map[string]string { return now().axons },
		open:  func(p string) error { opened = append(opened, p); return nil },
	}
	first := j.look(context.Background())
	own := j.own
	j.own = func(ctx context.Context) (node.Own, error) { looks++; return own(ctx) }
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	j.walk(ctx, first, func(s string) { said = append(said, s) })
	if first.line != "install it" || !reflect.DeepEqual(opened, []string{"http://in"}) || len(said) != 4 {
		t.Fatalf("first %q, then %q, opened %q", first.line, said, opened)
	}
	for i, want := range []string{"sign in", "now the other", "I see laptop, but no Axon", "laptop is connected"} {
		if !strings.Contains(said[i], want) {
			t.Errorf("step %d is %q, not %q", i, said[i], want)
		}
	}
}

// Without a screen it still says where to go.
func TestConnectingAComputerWithoutADesktop(t *testing.T) {
	if err := newJoiner(nil).open("http://x"); err == nil {
		t.Error("it claims to have opened a page")
	}
}
