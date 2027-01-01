package runner

import (
	"context"
	"errors"
	"testing"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/daemon/policy"
)

func TestTheRunnerNeverSaysYesForYou(t *testing.T) {
	q := acp.Question{
		ToolCall: acp.Update{Title: "Delete the database"},
		Options:  []acp.Answer{{ID: "ever", Kind: "allow_always"}, {ID: "yes", Kind: "allow_once"}, {ID: "no", Kind: "reject_once"}},
	}
	var asked string
	answer := func(err error) func(context.Context, string, string, policy.Call) error {
		return func(_ context.Context, who, job string, call policy.Call) error {
			asked = who + "/" + job + "/" + call.Title
			return err
		}
	}
	for want, may := range map[string]May{"yes": {Use: answer(nil)}, "no": {Use: answer(errors.New("no"))}} {
		if got := NewClaudeDriver("", may).ask(context.Background(), "job-1", "", q); got != want {
			t.Errorf("the agent heard %q, want %q", got, want)
		}
	}
	if asked != "Claude Code/job-1/Delete the database" {
		t.Errorf("you were asked %q", asked)
	}
	if got := NewClaudeDriver("", May{}).ask(context.Background(), "job-1", "", q); got != "no" {
		t.Errorf("with nobody to ask the agent heard %q", got)
	}
}
