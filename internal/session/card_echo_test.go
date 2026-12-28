package session

import (
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/internal/tools"
)

// The reply a free model gave every turn on 2026-10-26 once several folded
// runs were in its context as assistant turns: a copied card, no tool call.
const echoedCard = "[finished run #m241..#m242, folded; recall any id for the original text]\nread: fker/extension-fker.js (slice 80-90)\nran: git -C /c/Users/you/projects/vscode-axon diff --stat"

func TestFoldedRunsNeverOfferACopiedCardAsTheAnswer(t *testing.T) {
	b := newRunBuilder(t)
	b.user("check the diff")
	b.call(tools.Exec, map[string]any{"command": "git diff --stat"}, "exit_code: 0\n"+strings.Repeat("x", 2000), false)
	b.assistant("The diff is clean.")
	b.assistant(echoedCard)
	b.openRunTail()
	b.assistant(echoedCard) // recorded in the open run, which does not fold
	b.s.FoldRun(ClosedRuns(b.s)[0])
	for _, m := range b.s.ContextMessages(-1) {
		if m.Role == "assistant" && LooksLikeCardEcho(m.Content) {
			t.Fatalf("a card reached the context as an assistant turn: %.80s", m.Content)
		}
	}
	r := ClosedRuns(b.s)[0]
	w := summarizeWork(b.s, r.Start+1, r.End, ToolUses(b.s))
	if w.answer != "The diff is clean." || !strings.Contains(historyNote(b.s, []Run{r}, ToolUses(b.s)), "ran git diff --stat") {
		t.Fatalf("answer %q history %q", w.answer, historyNote(b.s, []Run{r}, ToolUses(b.s)))
	}
}
