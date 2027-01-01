package daemon

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/acp/key"
	"github.com/atakang7/axon/v2/daemon/client"
	"github.com/atakang7/axon/v2/daemon/node"
	"github.com/atakang7/axon/v2/daemon/policy"
	"github.com/atakang7/axon/v2/daemon/trust"
)

// keysOf is a machine of its own: its own key, nobody approved yet.
func keysOf(t *testing.T, name string) *trust.Keys {
	t.Helper()
	k, err := trust.Open(t.TempDir(), name)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// approve is the one step you take on each of two machines.
func approve(t *testing.T, on *trust.Keys, who *trust.Keys) {
	t.Helper()
	if err := on.Peers.Approve(who.Self.Name, who.Self.Pub); err != nil {
		t.Fatal(err)
	}
}

// serveTLS answers with h the way a daemon holding keys does.
func serveTLS(t *testing.T, keys *trust.Keys, h http.Handler) (addr string) {
	t.Helper()
	srv := httptest.NewUnstartedServer(h)
	srv.TLS = keys.ServerTLS()
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "https://")
}

// serveDaemon starts d and returns where it answers; d.Keys are this machine's.
func serveDaemon(t *testing.T, d *Daemon) (addr string) {
	t.Helper()
	if d.Keys == nil {
		d.Keys = keysOf(t, d.Name)
	}
	// What these tests do is allowed; who may do what has its own test.
	rules := policy.MachineManifest(d.Name)
	rules.Rules = map[string]string{outside: "free", devices: "free"}
	d.gate.rules = &rules
	return serveTLS(t, d.Keys, d.Handler())
}

// as makes a request arrive over keys' road.
func as(t *testing.T, keys *trust.Keys, r *http.Request) *http.Request {
	t.Helper()
	st := &tls.ConnectionState{}
	for _, der := range keys.Self.Cert.Certificate {
		c, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatal(err)
		}
		st.PeerCertificates = append(st.PeerCertificates, c)
	}
	r.TLS = st
	return r
}

// The address says nothing: this machine's own loopback without a key is a stranger.
func TestOnlyAKeyOpensTheDoor(t *testing.T) {
	d := &Daemon{Name: "box", Keys: keysOf(t, "box")}
	friend, stranger := keysOf(t, "friend"), keysOf(t, "stranger")
	approve(t, d.Keys, friend)
	voice, err := d.Keys.As(key.App, "voice")
	if err != nil {
		t.Fatal(err)
	}
	theirs, _ := stranger.As(key.App, "voice")
	for name, c := range map[string]struct {
		keys *trust.Keys
		code int
	}{"no key": {nil, 403}, "stranger": {stranger, 403}, "a stranger's app": {theirs, 403}, "friend": {friend, 400}, "itself": {d.Keys, 400}, "its own app": {voice, 400}} {
		for _, addr := range []string{"127.0.0.1:5", "100.117.47.78:5", "192.168.1.9:5"} {
			req := httptest.NewRequest("POST", "/exec", strings.NewReader("{}"))
			req.RemoteAddr = addr
			req.Header.Set("Authorization", "Bearer t0k")
			if c.keys != nil {
				as(t, c.keys, req)
			}
			rec := httptest.NewRecorder()
			d.Handler().ServeHTTP(rec, req)
			if rec.Code != c.code {
				t.Errorf("%s from %s: %d, want %d (%s)", name, addr, rec.Code, c.code, rec.Body)
			}
		}
	}
	if got := d.Keys.Waiting.All(); len(got) != 1 || got[0].Name != "stranger" {
		t.Errorf("waiting = %+v, want the stranger once", got)
	}
}

// Two machines work together once each said yes to the other, and stop at once
// when one takes it back.
func TestTwoMachinesJoinWithOneYesEach(t *testing.T) {
	t.Setenv("AXON_ENV_NEIGHBOURS", "off")
	t.Setenv("AXON_ENV_LISTEN", "127.0.0.1:1")
	lab, pc := &Daemon{Name: "lab", Folder: t.TempDir()}, keysOf(t, "pc")
	addr := serveDaemon(t, lab)
	run := func() (string, error) {
		out, _, err := (&client.Envs{Addrs: []string{addr}, Keys: pc}).Exec(t.Context(), "lab", "echo hi", "", 20)
		return out, err
	}
	if out, err := run(); err == nil || !strings.Contains(err.Error(), "axon key approve") {
		t.Fatalf("before any yes: (%q, %v)", out, err)
	}
	if _, err := pc.Approve("lab", ""); err != nil { // it was noticed while looking around
		t.Fatal(err)
	}
	if out, err := run(); err == nil {
		t.Fatalf("with only the caller's yes: %q", out)
	}
	if _, err := lab.Keys.Approve("pc", ""); err != nil {
		t.Fatal(err)
	}
	if out, err := run(); err != nil || !strings.Contains(out, "hi") {
		t.Fatalf("after both: (%q, %v)", out, err)
	}
	if _, err := lab.Keys.Peers.Revoke("pc"); err != nil {
		t.Fatal(err)
	}
	if out, err := run(); err == nil {
		t.Fatalf("after taking it back: %q", out)
	}
}

// A machine you never approved is sent nothing but the question who it is,
// whatever it calls itself.
func TestADiscoveredStrangerGetsNothing(t *testing.T) {
	t.Setenv("AXON_ENV_NEIGHBOURS", "off")
	t.Setenv("AXON_ENV_LISTEN", "127.0.0.1:1")
	got := make(chan string, 64)
	pc := keysOf(t, "pc")
	approve(t, pc, keysOf(t, "lab"))
	addr := serveTLS(t, keysOf(t, "lab"), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- r.URL.Path
		writeJSON(w, client.Status{Name: "lab"})
	}))
	if _, _, err := (&client.Envs{Addrs: []string{addr}, Keys: pc, Local: t.TempDir()}).Exec(context.Background(), "lab", "echo hi", "", 5); err == nil {
		t.Fatal("a stranger using an approved name was given work")
	}
	close(got)
	for p := range got {
		if p != "/status" {
			t.Errorf("the stranger was sent %q", p)
		}
	}
}

func portOf(addr string) string { _, p, _ := net.SplitHostPort(addr); return p }

// A machine you let in may use this one, not pass through it to a third.
func TestALetInMachineCannotReachAThirdThroughThisOne(t *testing.T) {
	d := &Daemon{Name: "pc"}
	h := d.messages("talk to its agents", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) }))
	for _, road := range []string{home.ACPPath, "/v1/agents", "/v1/messages"} {
		r := httptest.NewRequest(http.MethodGet, road+"?machine=third", nil)
		r = r.WithContext(context.WithValue(r.Context(), callerKey{}, node.PeerIdentity{Machine: "lab"}))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "ask that machine yourself") {
			t.Errorf("%s: a let-in machine got %d %q", road, w.Code, w.Body.String())
		}
	}
}
