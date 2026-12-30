package axon

import (
	"errors"
	"testing"
)

func TestGuardCallRefusesPlaceholderContent(t *testing.T) {
	a := &Agent{}
	tc := ToolCall{ID: "1"}
	tc.Function.Name = "write_file"
	if _, stop := a.guardCall(tc, []byte(`{"path":"b.py","content":"[15919 characters written to b.py; the file on disk is the source of truth]"}`)); !stop {
		t.Fatal("placeholder write was allowed")
	}
	if _, stop := a.guardCall(tc, []byte(`{"path":"b.py","content":"print(1)"}`)); stop {
		t.Fatal("real write was refused")
	}
}

func TestGuardCallCapsEnvFailures(t *testing.T) {
	a := &Agent{}
	tc := ToolCall{ID: "1"}
	tc.Function.Name = "env_list"
	for i := 0; i < envFailCap; i++ {
		if _, stop := a.guardCall(tc, []byte(`{}`)); stop {
			t.Fatalf("refused after %d failures", i)
		}
		a.noteEnvResult("env_list", errors.New("down"))
	}
	if _, stop := a.guardCall(tc, []byte(`{}`)); !stop {
		t.Fatal("not refused after cap")
	}
	a.noteEnvResult("env_list", nil)
	if _, stop := a.guardCall(tc, []byte(`{}`)); stop {
		t.Fatal("still refused after success")
	}
}
