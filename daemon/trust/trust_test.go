package trust

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/atakang7/axon/v2/acp/key"
)

func TestMachineKeysMutualTLSAndInstantRevocation(t *testing.T) {
	dirA, dirB, dirC := t.TempDir(), t.TempDir(), t.TempDir()

	// 1. Each machine creates and seals its own private key, and reloads it.
	idA, err := key.LoadOrCreate(dirA, "machine-a")
	if err != nil {
		t.Fatal(err)
	}
	idA2, err := key.LoadOrCreate(dirA, "machine-a")
	if err != nil {
		t.Fatal(err)
	}
	if idA.Fingerprint() != idA2.Fingerprint() {
		t.Fatalf("reloaded key fingerprint changed: %s vs %s", idA.Fingerprint(), idA2.Fingerprint())
	}

	idB, err := key.LoadOrCreate(dirB, "machine-b")
	if err != nil {
		t.Fatal(err)
	}

	// 2. Machine A approves Machine B (and B approves A). Nobody knows C.
	ring := func(dir, name string) *Keys {
		k, err := Open(dir, name)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	a, b, c := ring(dirA, "machine-a"), ring(dirB, "machine-b"), ring(dirC, "stranger")
	peersA := a.Peers
	if _, err := a.Approve("machine-b", idB.PublicString()); err != nil {
		t.Fatal(err)
	}
	for _, k := range []*Keys{b, c} {
		if _, err := k.Approve("machine-a", idA.PublicString()); err != nil {
			t.Fatal(err)
		}
	}

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, err := a.Authenticate(r)
		if err != nil {
			http.Error(w, "unauthorized", http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte(id.Kind + " " + id.Subject + " of " + id.Machine))
	}))
	srv.TLS = a.ServerTLS()
	srv.StartTLS()
	defer srv.Close()
	ask := func(k *Keys) (int, string) {
		resp, err := k.Client(0).Get(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}

	// 3. Approved B comes in, and so does an agent B vouches for. C does not.
	clientB := b.Client(0)
	resp, err := clientB.Get(srv.URL)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("approved machine-b: %v %v", resp, err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	coder, err := b.As("agent", "coder")
	if err != nil {
		t.Fatal(err)
	}
	if code, who := ask(coder); code != 200 || who != "agent coder of machine-b" {
		t.Fatalf("machine-b's coder: %d %q", code, who)
	}
	if code, _ := ask(c); code != http.StatusForbidden {
		t.Fatalf("stranger: %d", code)
	}

	// 4. Nobody talks to a machine whose key they do not know.
	if _, err := ring(t.TempDir(), "other").Client(0).Get(srv.URL); err == nil {
		t.Fatal("a client talked to a daemon it never approved")
	}

	// 5. Revoke Machine B: refused IMMEDIATELY even on the already-open keep-alive TLS connection!
	removed, err := peersA.Revoke("machine-b")
	if err != nil || !removed {
		t.Fatalf("Revoke(machine-b) = (%v, %v)", removed, err)
	}
	resp2, err := clientB.Get(srv.URL)
	if err == nil {
		resp2.Body.Close()
		if resp2.StatusCode != http.StatusForbidden {
			t.Fatalf("revoked machine-b on open conn got %d, want 403", resp2.StatusCode)
		}
	}
}
