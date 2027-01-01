package control

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/atakang7/axon/v2/acp/home"
)

// A window asks its own daemon about another machine.
func TestADaemonPassesOnWhatIsForAnotherMachine(t *testing.T) {
	far := NewManager("far", nil)
	there := httptest.NewServer(Handler(far))
	defer there.Close()
	near := NewManager("near", nil)
	near.SetPeerDiscovery(func(context.Context) []PeerNode {
		return []PeerNode{{Name: "near", Local: true}, {Name: "far", BaseURL: there.URL, HTTP: there.Client()}}
	})
	here := httptest.NewServer(Handler(near))
	defer here.Close()

	for _, name := range []string{"", "near", "far"} {
		window := &home.FleetClient{BaseURL: here.URL, HTTP: here.Client(), Machine: name}
		if _, err := window.List(context.Background()); err != nil {
			t.Errorf("%q: %v", name, err)
		}
	}
	there.Close()
	for _, name := range []string{"far", "nobody"} {
		window := &home.FleetClient{BaseURL: here.URL, HTTP: here.Client(), Machine: name}
		if _, err := window.List(context.Background()); err == nil {
			t.Errorf("%q answered", name)
		}
	}
}
