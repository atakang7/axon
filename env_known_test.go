package axon

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// lanListen listens on an address of this machine that counts as the network.
func lanListen(t *testing.T) net.Listener {
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		n, ok := a.(*net.IPNet)
		if !ok || n.IP.To4() == nil || trustedPeer(net.JoinHostPort(n.IP.String(), "1")) {
			continue
		}
		if l, err := net.Listen("tcp", net.JoinHostPort(n.IP.String(), "0")); err == nil {
			return l
		}
	}
	t.Skip("this machine has no network address")
	return nil
}

func serveLAN(t *testing.T, h http.Handler) string {
	srv := httptest.NewUnstartedServer(h)
	srv.Listener.Close()
	srv.Listener = lanListen(t)
	srv.Start()
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://")
}

func TestAStrangerOnTheNetworkGetsNothing(t *testing.T) {
	ctx := context.Background()
	real := serveLAN(t, (&EnvDaemon{Name: "lab", Token: "t0k"}).Handler())
	var leaked, asked atomic.Int64
	// It answers with whatever the real daemon says, to look like it.
	stranger := serveLAN(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			leaked.Add(1)
		}
		if r.URL.Path != "/status" {
			asked.Add(1)
		}
		req, _ := http.NewRequest(r.Method, "http://"+real+r.URL.Path, nil)
		req.Header = r.Header.Clone()
		res, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			return
		}
		defer res.Body.Close()
		_, _ = io.Copy(w, res.Body)
	}))

	mine := &Envs{Token: "t0k"}
	if got := mine.probe(ctx, []string{real}); len(got) != 1 || !got[0].Known() || got[0].Proof != "" {
		t.Fatalf("the user's own machine is not known: %+v", got)
	}
	if got := (&Envs{Token: "other"}).probe(ctx, []string{real}); len(got) != 1 || got[0].Known() {
		t.Errorf("another token was good enough: %+v", got)
	}
	if got := (&Envs{Addrs: []string{real}}).probe(ctx, []string{real}); len(got) != 1 || !got[0].Known() {
		t.Errorf("a machine the user named is not known: %+v", got)
	}
	e := &Envs{Token: "t0k", Share: "//me/work", User: "me", Pass: "secret"}
	e.found, e.foundAt = e.probe(ctx, []string{stranger}), time.Now()
	if len(e.found) != 1 || e.found[0].Known() {
		t.Fatalf("the stranger passed: %+v", e.found)
	}
	if _, _, err := e.Exec(ctx, "lab", "echo hi", "", 5); err == nil {
		t.Error("a command ran on a stranger's machine")
	}
	// Found first, it still does not take the place of the real one.
	if got := e.probe(ctx, []string{stranger, real}); len(got) != 1 || got[0].Addr != real {
		t.Errorf("the stranger took the name: %+v", got)
	}
	if leaked.Load()+asked.Load() != 0 {
		t.Error("the stranger was given something")
	}
}

func TestAProofIsForOneAddressAndOneQuestion(t *testing.T) {
	p := envProof("t0k", "q", "10.0.0.2:19336")
	if p == "" || p != envProof("t0k", "q", "[::ffff:10.0.0.2]:19336") {
		t.Fatal("the same address, written another way, does not match")
	}
	for _, other := range []string{envProof("t0k", "q", "10.0.0.3:19336"), envProof("t0k", "r", "10.0.0.2:19336"), envProof("t1k", "q", "10.0.0.2:19336")} {
		if other == p {
			t.Error("a proof is good for something else")
		}
	}
	if envProof("", "q", "10.0.0.2:1") != "" || envProof("t0k", "", "10.0.0.2:1") != "" {
		t.Error("something was proved with nothing")
	}
}
