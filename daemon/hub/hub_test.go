package hub

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestHubJoinSignVerifyRollbackAndBackup(t *testing.T) {
	h, err := Open(t.TempDir(), "my-hub")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Bootstrap the very first trusted device; second bootstrap is refused.
	first, err := h.BootstrapFirst(Manifest{
		Kind: KindMachine,
		Name: "owner-pc",
		Can:  []string{"read", "send", "approve", "settings"},
		Rules: map[string]string{
			"internet": "free",
			"devices":  "ask",
			"outside":  "ask",
		},
	})
	if err != nil {
		t.Fatalf("BootstrapFirst: %v", err)
	}
	if _, err := h.BootstrapFirst(Manifest{Kind: KindMachine, Name: "other"}); !errors.Is(err, ErrBootstrapClosed) {
		t.Fatalf("second bootstrap = %v, want ErrBootstrapClosed", err)
	}

	// 2. App (Voice) and Agent (Coder) join via the exact same path.
	reqVoice, err := h.RequestJoin(Manifest{
		Kind: KindApp,
		Name: "voice",
		Can:  []string{"read", "send"},
	})
	if err != nil {
		t.Fatal(err)
	}
	signedVoice, err := h.Approve(first.Key(), reqVoice.ID)
	if err != nil {
		t.Fatalf("Approve voice: %v", err)
	}

	// Voice cannot approve anything (has only read, send).
	reqSelf, _ := h.RequestJoin(Manifest{Kind: KindAgent, Name: "coder", Can: []string{"shell", "outside"}})
	if _, err := h.Approve(signedVoice.Key(), reqSelf.ID); !errors.Is(err, ErrNotTrusted) {
		t.Fatalf("voice approving = %v, want ErrNotTrusted", err)
	}

	// Owner approves coder v1, then updates to v2 with fewer rights.
	coderV1, err := h.Approve(first.Key(), reqSelf.ID)
	if err != nil {
		t.Fatal(err)
	}
	reqV2, _ := h.RequestJoin(Manifest{Kind: KindAgent, Name: "coder", Can: []string{"read"}})
	coderV2, err := h.Approve(first.Key(), reqV2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if coderV2.Version != 2 {
		t.Fatalf("coderV2.Version = %d, want 2", coderV2.Version)
	}

	// 3. Changing one letter in a signed manifest is refused.
	tampered := coderV2
	tampered.Name = "codex"
	if err := Verify(h.PublicKey(), tampered); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("tampered manifest = %v, want ErrBadSignature", err)
	}

	// 4. Local cache keeps signed copy offline and refuses rollback to v1.
	cache, err := OpenCache(filepath.Join(t.TempDir(), "cache.json"), h.PublicKey())
	if err != nil {
		t.Fatal(err)
	}
	if err := cache.Put(coderV2); err != nil {
		t.Fatalf("cache.Put v2: %v", err)
	}
	if err := cache.Put(coderV1); !errors.Is(err, ErrRollback) {
		t.Fatalf("cache.Put v1 rollback = %v, want ErrRollback", err)
	}

	// 5. Backup & restore onto a new machine preserves signing key and members.
	bak, err := h.ExportBackup()
	if err != nil {
		t.Fatal(err)
	}
	h2, err := RestoreFromBackup(t.TempDir(), bak)
	if err != nil {
		t.Fatalf("RestoreFromBackup: %v", err)
	}
	if got, ok := h2.Get(coderV2.Key()); !ok || Verify(h2.PublicKey(), got) != nil {
		t.Fatalf("restored hub missing or invalid coder manifest: ok=%v", ok)
	}
	if len(h2.Members()) != 3 {
		t.Fatalf("restored members = %d, want 3", len(h2.Members()))
	}
}
