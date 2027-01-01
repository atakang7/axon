package daemon

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/atakang7/axon/v2/daemon/client"
	"github.com/atakang7/axon/v2/daemon/node"
	"github.com/atakang7/axon/v2/plug/tailscale"
)

// onTailnet is the daemon's own rule with a Tailscale that knows every address
// in its range except 100.66.6.6.
func onTailnet(token string) node.Authenticator {
	return node.ChainAuth{
		node.TokenAuth{Token: token, AllowLoopback: true},
		tailscale.Auth{WhoIs: func(_ context.Context, addr string) (string, error) {
			if strings.HasPrefix(addr, "100.66.6.6:") {
				return "", errors.New("no such peer")
			}
			return "me", nil
		}},
	}
}

func TestATailnetLookalikeIsRefused(t *testing.T) {
	for addr, want := range map[string]bool{"100.117.47.78:5": true, "100.66.6.6:5": false} {
		req := httptest.NewRequest("POST", "/exec", nil)
		req.RemoteAddr = addr
		if _, err := onTailnet("").Authenticate(req); (err == nil) != want {
			t.Errorf("%s: %v", addr, err)
		}
	}
}

// lanAddr is this machine's address on a network, which is what a discovered
// daemon answers at.
func lanAddr(t *testing.T) string {
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && !n.IP.IsLoopback() && !n.IP.IsLinkLocalUnicast() {
			return n.IP.String()
		}
	}
	t.Skip("no network address on this machine")
	return ""
}

// seenBy starts h on the network and a daemon on this machine that lists it, so
// a client finds h the way it finds a machine it was never told about.
func seenBy(t *testing.T, h http.Handler) (configured string) {
	ln, err := net.Listen("tcp", net.JoinHostPort(lanAddr(t), "0"))
	if err != nil {
		t.Fatal(err)
	}
	found := &httptest.Server{Listener: ln, Config: &http.Server{Handler: h}}
	found.Start()
	t.Cleanup(found.Close)
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, client.Status{Name: "first", Seen: []string{ln.Addr().String()}})
	}))
	t.Cleanup(first.Close)
	return strings.TrimPrefix(first.URL, "http://")
}

func TestADiscoveredStrangerGetsNothing(t *testing.T) {
	t.Setenv("AXON_ENV_NEIGHBOURS", "off")
	var mu sync.Mutex
	var got []string
	addr := seenBy(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = append(got, r.URL.Path+r.Header.Get("Authorization"))
		mu.Unlock()
		w.Header().Set(client.ProofHeader, client.Proof("wrong", r.Header.Get(client.ChallengeHeader), "x"))
		writeJSON(w, client.Status{Name: "stranger"})
	}))
	e := &client.Envs{Addrs: []string{addr}, Token: "t0k", Local: t.TempDir()}
	_, _, err := e.Exec(t.Context(), "stranger", "echo hi", "", 5)
	if err == nil || !strings.Contains(err.Error(), "AXON_ENVD_TOKEN") || !strings.Contains(err.Error(), "AXON_ENVS") {
		t.Fatalf("err = %v", err)
	}
	for _, r := range got {
		if r != "/status" {
			t.Errorf("the stranger was sent %q", r)
		}
	}
	e.TrustPeer = func(context.Context, string) bool { return true }
	for _, st := range e.Discover(t.Context()) {
		if st.Name == "stranger" && !st.Trusted() {
			t.Error("a peer the private network vouches for is not trusted")
		}
	}
}

func TestADiscoveredDaemonWithTheTokenWorks(t *testing.T) {
	t.Setenv("AXON_ENV_NEIGHBOURS", "off")
	d := &Daemon{Name: "lab", Token: "t0k", Folder: t.TempDir(), Authenticator: onTailnet("t0k")}
	e := &client.Envs{Addrs: []string{seenBy(t, d.Handler())}, Token: "t0k"}
	out, code, err := e.Exec(t.Context(), "lab", "echo hi", "", 20)
	if err != nil || code != 0 || !strings.Contains(out, "hi") {
		t.Fatalf("(%q, %d, %v)", out, code, err)
	}
}

// A machine that passes the question on to a real daemon gets an answer for
// that daemon's address, not its own.
func TestARelayedProofIsNotAccepted(t *testing.T) {
	t.Setenv("AXON_ENV_NEIGHBOURS", "off")
	real := httptest.NewServer((&Daemon{Name: "lab", Token: "t0k"}).Handler())
	defer real.Close()
	addr := seenBy(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req, _ := http.NewRequest(http.MethodGet, real.URL+"/status", nil)
		req.Header = r.Header
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return
		}
		resp.Body.Close()
		w.Header().Set(client.ProofHeader, resp.Header.Get(client.ProofHeader))
		writeJSON(w, client.Status{Name: "relay"})
	}))
	for _, st := range (&client.Envs{Addrs: []string{addr}, Token: "t0k"}).Discover(t.Context()) {
		if st.Name == "relay" && st.Trusted() {
			t.Fatal("a relayed proof was accepted")
		}
	}
}
