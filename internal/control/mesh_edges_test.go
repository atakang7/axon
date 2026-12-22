package control

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestAPreviewNeverSeesTheDaemonsToken(t *testing.T) {
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "auth=%q path=%s", r.Header.Get("Authorization"), r.URL.EscapedPath())
	}))
	defer page.Close()
	u, _ := url.Parse(page.URL)
	m := &Manager{machine: "here"}
	r := httptest.NewRequest("GET", "/v1/proxy/local/"+u.Port()+"/a%2Fb/c", nil)
	r.Header.Set("Authorization", "Bearer secret")
	w := httptest.NewRecorder()
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/proxy/{machine}/{port}/{rest...}", func(w http.ResponseWriter, r *http.Request) {
		m.ServeRemotePortProxy(w, r, r.PathValue("machine"), r.PathValue("port"), r.PathValue("rest"))
	})
	mux.ServeHTTP(w, r)
	if out := w.Body.String(); out != `auth="" path=/a%2Fb/c` {
		t.Fatalf("the preview got %s", out)
	}
}

func TestPreviewProxySaysWhatIsWrong(t *testing.T) {
	m := &Manager{machine: "here"}
	for _, c := range []struct {
		machine, port string
		code          int
	}{{"local", "no", 400}, {"local", "0", 400}, {"local", "70000", 400}, {"nowhere", "80", 404}, {"here", "1", 502}} {
		w := httptest.NewRecorder()
		m.ServeRemotePortProxy(w, httptest.NewRequest("GET", "/", nil), c.machine, c.port, "")
		if w.Code != c.code {
			t.Errorf("%s:%s answered %d, want %d (%s)", c.machine, c.port, w.Code, c.code, strings.TrimSpace(w.Body.String()))
		}
	}
}

func TestAMachineThatCannotBeReachedIsNotOnline(t *testing.T) {
	gone := httptest.NewServer(nil)
	gone.Close()
	m := &Manager{machine: "here", peersFn: func(context.Context) []PeerNode {
		return []PeerNode{{Name: "here", Local: true}, {Name: "gone", BaseURL: gone.URL}, {Name: "no address"}}
	}}
	for _, p := range m.MeshOverview(context.Background(), true).Peers {
		if p.Online != p.Local {
			t.Errorf("%s online = %v", p.Name, p.Online)
		}
	}
}

func TestABusyMachineIsNotOff(t *testing.T) {
	busy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/agents" {
			time.Sleep(1800 * time.Millisecond)
			fmt.Fprint(w, `[{"id":"a1","name":"shop"}]`)
			return
		}
		fmt.Fprint(w, `[]`)
	}))
	defer busy.Close()
	m := &Manager{machine: "here", peersFn: func(context.Context) []PeerNode {
		return []PeerNode{{Name: "here", Local: true}, {Name: "lab", BaseURL: busy.URL}}
	}}
	all := m.MeshOverview(context.Background(), true)
	if !all.Peers[1].Online || len(all.Agents) != 1 {
		t.Fatalf("a busy machine counts as off: %+v, agents %+v", all.Peers[1], all.Agents)
	}
}

func TestAMachineThatIsOffIsGivenUpOnQuickly(t *testing.T) {
	ctx, cancel := reached(context.Background(), 20*time.Millisecond, time.Minute)
	defer cancel()
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting for a machine nobody answers at")
	}
}
