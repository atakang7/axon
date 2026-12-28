package axon

import (
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/internal/session"
)

// A delegate landing or a late brother answer is a harness note, not the
// user's request: it must not start a new run (which resets budgets and
// folds the work) or stand in for the request reviewers are shown.
func TestHarnessNotesDoNotStartRuns(t *testing.T) {
	b := newRunBuilder(t)
	b.user("build the Orbit turntable page")
	b.s.Append(Msg{Role: "user", Content: session.DelegateLandedNote + "\nbrother wrote orbit-model.js"})
	b.s.Append(Msg{Role: "user", Content: session.BrotherArrivedNote + "; proceed"})
	if n := len(session.Runs(b.s)); n != 1 {
		t.Fatalf("runs = %d, want 1", n)
	}
	a := &Agent{session: b.s}
	if ctx := a.frontierContext(true, false, false); !strings.Contains(ctx, "build the Orbit turntable page") {
		t.Fatalf("reviewers got the wrong request: %q", ctx)
	}
}
