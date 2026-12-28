package axon

import (
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/internal/session"
)

func TestContextSnapshotMarksFoldedWorkAndTheGoal(t *testing.T) {
	resetMeter(t)
	b := bigHistory(t, 4)
	a := &Agent{session: b.s, settings: Settings{}.WithDefaults()}
	b.s.FoldRun(session.ClosedRuns(b.s)[0])
	b.s.Todos = []Todo{{Content: "finish", Status: "in_progress"}}
	snap := a.ContextSnapshot()
	folded, history, state := 0, 0, 0
	for _, blk := range snap.Blocks {
		switch blk.State {
		case "folded":
			folded++
			if blk.Role == "user" && blk.Text != "request 0" {
				t.Fatalf("a folded request is not the user's words alone: %.60s", blk.Text)
			}
			if blk.Role == "assistant" && blk.Text != "done 0" {
				t.Fatalf("folded answer: %.60s", blk.Text)
			}
		case "history":
			history++
			if !strings.Contains(blk.Text, "read 6 file(s); wrote out0.go") {
				t.Fatalf("history note: %s", blk.Text)
			}
		case "state":
			state++
		}
	}
	if folded != 2 || history != 1 || state != 1 || snap.Blocks[len(snap.Blocks)-1].State != "state" {
		t.Fatalf("folded %d history %d state %d last %q", folded, history, state, snap.Blocks[len(snap.Blocks)-1].State)
	}
}
