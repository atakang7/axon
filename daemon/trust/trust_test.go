package trust

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestMachineKeysMutualTLSAndInstantRevocation(t *testing.T) {
	dirA, dirB, dirC := t.TempDir(), t.TempDir(), t.TempDir()

	// 1. Each machine creates and seals its own private key, and reloads it.
	idA, err := LoadOrCreate(dirA, "machine-a")
	if err != nil {
		t.Fatal(err)
	}
	idA2, err := LoadOrCreate(dirA, "machine-a")
	if err != nil {
		t.Fatal(err)
	}
	if idA.Fingerprint() != idA2.Fingerprint() {
		t.Fatalf("reloaded key fingerprint changed: %s vs %s", idA.Fingerprint(), idA2.Fingerprint())
	}

	idB, err := LoadOrCreate(dirB, "machine-b")
	if err != nil {
		t.Fatal(err)
	}
	idC, err := LoadOrCreate(dirC, "stranger")
	if err != nil {
		t.Fatal(err)
	}

	// 2. Machine A approves Machine B (and B approves A). Stranger C is not approved.
	peersA, err := NewList(filepath.Join(dirA, "peers.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if err := peersA.Approve("machine-b", idB.Pub); err != nil {
		t.Fatal(err)
	}
	peersB, err := NewList(filepath.Join(dirB, "peers.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if err := peersB.Approve("machine-a", idA.Pub); err != nil {
		t.Fatal(err)
	}

	authA := MTLSAuth{Peers: peersA}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, err := authA.Authenticate(r)
		if err != nil {
			http.Error(w, "unauthorized", http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte("hello " + id.Subject))
	}))
	srv.TLS = ServerTLSConfig(idA, peersA)
	srv.StartTLS()
	defer srv.Close()

	// 3. Approved Machine B connects over plain local TCP (no Tailscale) with mTLS -> 200 OK.
	clientB := &http.Client{Transport: &http.Transport{TLSClientConfig: ClientTLSConfig(idB, peersB)}}
	resp, err := clientB.Get(srv.URL)
	if err != nil {
		t.Fatalf("approved machine-b failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("approved machine-b status = %d, want 200", resp.StatusCode)
	}

	// 4. Unapproved Stranger C on the same loopback network -> refused at TLS handshake.
	peersC, _ := NewList("")
	_ = peersC.Approve("machine-a", idA.Pub)
	clientC := &http.Client{Transport: &http.Transport{TLSClientConfig: ClientTLSConfig(idC, peersC)}}
	if resp, err := clientC.Get(srv.URL); err == nil {
		resp.Body.Close()
		t.Fatalf("unapproved stranger C should be refused, got %d", resp.StatusCode)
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
