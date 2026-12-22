package feedback

import (
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/proof"
)

// Who asks hears the answer, not a title and not that nothing was changed.
func TestAnAnswerIsToldWhole(t *testing.T) {
	c := proof.NewCollector(t.TempDir(), nil).Collect(t.Context(), control.AgentState{ID: "pc:w1", Project: "shop", Cwd: t.TempDir()},
		control.Turn{Prompt: "why is it slow?", Known: true, Look: true, Reply: "## Why\n\nEvery page reads all prices from the disk again, and there are about four thousand of them by now.\n\n- **Keeping** them in memory would make it quick."})
	got := line(c)
	for _, want := range []string{"four thousand of them by now", "Keeping them in memory would make it quick"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q is missing in %q", want, got)
		}
	}
	for _, not := range []string{"no file", "check", "*", "#"} {
		if strings.Contains(got, not) {
			t.Errorf("%q does not belong in %q", not, got)
		}
	}
}
