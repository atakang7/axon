package axon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestContractGateBlocksWorkUntilBrotherAgrees(t *testing.T) {
	a := &Agent{session: &Session{}, tools: []Tool{{Name: "brother"}}}
	a.settings.Review.Contract = "CONTRACT.md"
	game := json.RawMessage(`{"path":"index.html","content":"x"}`)
	if msg := a.contractBlock(toolWrite, game); !strings.Contains(msg, "contract first") {
		t.Fatalf("work before a contract was not refused: %q", msg)
	}
	if msg := a.contractBlock(toolWrite, json.RawMessage(`{"path":"CONTRACT.md","content":"x"}`)); msg != "" {
		t.Fatalf("writing the contract itself was refused: %q", msg)
	}
	call := func(id, name, args, out string) {
		tc := ToolCall{ID: id}
		tc.Function.Name, tc.Function.Arguments = name, args
		a.session.Messages = append(a.session.Messages,
			Msg{Role: "assistant", ToolCalls: []ToolCall{tc}},
			Msg{Role: "tool", ToolCallID: id, Content: out})
	}
	call("1", toolWrite, `{"path":"CONTRACT.md","content":"x"}`, "ok")
	if a.contractBlock(toolWrite, game) == "" {
		t.Fatal("a contract nobody agreed to unlocked the work")
	}
	call("2", "mentor__brother", `{"prompt":"agree?","artifacts":["CONTRACT.md"]}`, "# Frontier Council — 1/1 Brothers Responded\nNOT YET — no acceptance checks")
	if a.contractBlock(toolWrite, game) == "" {
		t.Fatal("NOT YET unlocked the work")
	}
	call("2b", "mentor__brother", `{"prompt":"agree?","artifacts":["CONTRACT.md"]}`, "# Frontier Council — 1/1 Brothers Responded\nAGREED — lock it")
	if msg := a.contractBlock(toolWrite, game); msg != "" {
		t.Fatalf("agreed contract still blocks: %q", msg)
	}
	call("3", toolWrite, `{"path":"CONTRACT.md","content":"y"}`, "ok")
	if a.contractBlock(toolWrite, game) == "" {
		t.Fatal("a changed contract kept the old agreement")
	}
	// A second NOT YET unblocks building so contract negotiation never deadlocks.
	call("4", "mentor__brother", `{"prompt":"agree?","artifacts":["CONTRACT.md"]}`, "# Frontier Council — 1/1 Brothers Responded\nNOT YET — minor wording nit")
	if msg := a.contractBlock(toolWrite, game); msg != "" {
		t.Fatalf("second NOT YET still deadlocked writes: %q", msg)
	}
}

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
