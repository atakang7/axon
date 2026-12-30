package axon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCouncilCallAlwaysCarriesContract(t *testing.T) {
	a := &Agent{session: &Session{Cwd: "/w"}}
	a.settings.Review.Contract = "CONTRACT.md"
	out := string(a.attachContract("mentor__council", json.RawMessage(`{"prompt":"x","artifacts":["a.png"]}`)))
	if !strings.Contains(out, "CONTRACT.md") || !strings.Contains(out, "a.png") {
		t.Fatalf("contract not attached: %s", out)
	}
	same := `{"artifacts":["CONTRACT.md"]}`
	if string(a.attachContract("mentor__council", json.RawMessage(same))) != same {
		t.Fatal("contract attached twice")
	}
	if string(a.attachContract("write", json.RawMessage(same))) != same {
		t.Fatal("non-council call changed")
	}
}

func TestBrotherReviewCarriesContractWithoutConfig(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "CONTRACT.md"), []byte("ideal"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := &Agent{session: &Session{Cwd: dir}}
	out := string(a.attachContract("mentor__brother", json.RawMessage(`{"prompt":"review","artifacts":["shot.png"]}`)))
	if !strings.Contains(out, "CONTRACT.md") || !strings.Contains(out, "shot.png") {
		t.Fatalf("screenshot review lost the contract: %s", out)
	}
	none := `{"prompt":"x"}`
	if string((&Agent{session: &Session{Cwd: t.TempDir()}}).attachContract("mentor__brother", json.RawMessage(none))) != none {
		t.Fatal("attached a contract that does not exist")
	}
}

func TestBrotherPromptCarriesRunLedger(t *testing.T) {
	b := newRunBuilder(t)
	b.user("build a page")
	a := &Agent{session: b.s}
	a.markRunStart()
	a.session.Requests += 7
	a.session.Cost += 0.42
	out := a.attachLedger(json.RawMessage(`{"prompt":"review this"}`))
	var args map[string]any
	if err := json.Unmarshal(out, &args); err != nil {
		t.Fatal(err)
	}
	p, _ := args["prompt"].(string)
	for _, want := range []string{"[run ledger]", "7 model steps", "$0.42", "STOP", "review this"} {
		if !strings.Contains(p, want) {
			t.Errorf("ledger prompt lacks %q: %s", want, p)
		}
	}
}
