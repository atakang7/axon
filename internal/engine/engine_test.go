package engine

import (
	"context"
	"encoding/json"
	"testing"
)

type danglingColonHook struct{ BaseHook }

func (danglingColonHook) AfterModel(_ context.Context, st *TurnState, reply ModelReply) Verdict {
	if reply.ToolCalls == 0 && len(reply.Content) > 0 && reply.Content[len(reply.Content)-1] == ':' && st.Inc("dangling") == 1 {
		return Verdict{Decision: RetryWithNote, Note: "call a tool or finish"}
	}
	return Verdict{}
}

type blockExecHook struct{ BaseHook }

func (blockExecHook) BeforeTool(_ context.Context, _ *TurnState, call ToolInvocation) Verdict {
	if call.Name == "exec" {
		return Verdict{Decision: RefuseTool, Note: "refused by policy"}
	}
	return Verdict{}
}

func TestHookChainComposition(t *testing.T) {
	ctx := context.Background()
	st := NewTurnState(1, 10)
	chain := HookChain{danglingColonHook{}, blockExecHook{}}

	// First dangling colon triggers RetryWithNote.
	v := chain.AfterModel(ctx, st, ModelReply{Content: "Fixing both:"})
	if v.Decision != RetryWithNote || v.Note != "call a tool or finish" {
		t.Fatalf("first AfterModel = %+v", v)
	}
	// Second dangling colon does not loop forever.
	if v2 := chain.AfterModel(ctx, st, ModelReply{Content: "Still:"}); v2.Decision != Continue {
		t.Fatalf("second AfterModel = %+v, want Continue", v2)
	}

	// BeforeTool blocks exec but allows read.
	if v := chain.BeforeTool(ctx, st, ToolInvocation{Name: "exec", Args: json.RawMessage(`{}`)}); v.Decision != RefuseTool {
		t.Fatalf("exec BeforeTool = %+v, want RefuseTool", v)
	}
	if v := chain.BeforeTool(ctx, st, ToolInvocation{Name: "read", Args: json.RawMessage(`{}`)}); v.Decision != Continue {
		t.Fatalf("read BeforeTool = %+v, want Continue", v)
	}

	// TurnState notes drain cleanly.
	st.AddNote("note-1")
	st.AddNote("note-2")
	if got := st.DrainNotes(); len(got) != 2 {
		t.Fatalf("DrainNotes = %v", got)
	}
	if got := st.DrainNotes(); len(got) != 0 {
		t.Fatalf("second DrainNotes = %v, want empty", got)
	}
}
