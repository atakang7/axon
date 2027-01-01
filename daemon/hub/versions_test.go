package hub

import (
	"slices"
	"testing"
)

func TestVersionedAgentsPinnedInheritanceAndRollback(t *testing.T) {
	h, err := Open(t.TempDir(), "hub")
	if err != nil {
		t.Fatal(err)
	}
	owner, err := h.BootstrapFirst(Manifest{Kind: KindMachine, Name: "pc", Can: []string{"approve"}})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Create coder v1 and v2.
	r1, _ := h.RequestJoin(Manifest{Kind: KindAgent, Name: "coder", Can: []string{"read"}, Body: "model: m1"})
	_, _ = h.Approve(owner.Key(), r1.ID)

	r2, _ := h.RequestJoin(Manifest{Kind: KindAgent, Name: "coder", Can: []string{"read", "write"}, Body: "model: m2"})
	coderV2, err := h.Approve(owner.Key(), r2.ID)
	if err != nil || coderV2.Version != 2 {
		t.Fatalf("coder v2: %+v err=%v", coderV2, err)
	}

	// 2. Make a child "reviewer" from coder (auto-pins to coder@2) and preview before approval.
	pinned, preview, err := h.PinParent(Manifest{
		Kind:  KindAgent,
		Name:  "reviewer",
		From:  "coder",
		Rules: map[string]string{"internet": "never"},
	})
	if err != nil {
		t.Fatalf("PinParent: %v", err)
	}
	if pinned.From != "coder@2" {
		t.Fatalf("pinned.From = %q, want coder@2", pinned.From)
	}
	if !slices.Contains(preview.Can, "write") || preview.Rules["internet"] != "never" {
		t.Fatalf("preview mismatch: %+v", preview)
	}
	reqChild, _ := h.RequestJoin(pinned)
	signedChild, err := h.Approve(owner.Key(), reqChild.ID)
	if err != nil {
		t.Fatal(err)
	}

	// 3. Upgrade coder to v3 with a powerful new tool ("shell").
	r3, _ := h.RequestJoin(Manifest{Kind: KindAgent, Name: "coder", Can: []string{"read", "write", "shell"}, Body: "model: m3"})
	coderV3, err := h.Approve(owner.Key(), r3.ID)
	if err != nil || coderV3.Version != 3 {
		t.Fatalf("coder v3: %+v err=%v", coderV3, err)
	}

	// Child MUST still resolve against coder@2 (no "shell" tool!).
	eff, err := h.ResolveEffective(signedChild)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(eff.Can, "shell") {
		t.Fatalf("child silently inherited v3 tool 'shell': %+v", eff.Can)
	}
	if eff.Body != "model: m2" {
		t.Fatalf("child body = %q, want model: m2", eff.Body)
	}

	// 4. Going back to coder v2 is one step (Rollback creates v4 with v2's content).
	rolled, err := h.Rollback(owner.Key(), coderV2.Key(), 2)
	if err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if rolled.Version != 4 || slices.Contains(rolled.Can, "shell") || rolled.Body != "model: m2" {
		t.Fatalf("rolled back manifest mismatch: %+v", rolled)
	}
}
