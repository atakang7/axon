package axon

import (
	"context"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/internal/session"
)

// The reply a free model gave every turn on 2026-10-26 once several folded
// runs were in its context as assistant turns: a copied card, no tool call.
const echoedCard = "[finished run #m241..#m242, folded; recall any id for the original text]\nread: fker/extension-fker.js (slice 80-90)\nran: git -C /c/Users/you/projects/vscode-axon diff --stat"

func TestACopiedCardIsAskedAgainOnceInsteadOfEndingTheTurn(t *testing.T) {
	model := newQueueModel(
		scriptedReply{msg: finalMsg(echoedCard)},
		scriptedReply{msg: finalMsg("Done: the diff is clean.")},
	)
	cfg := noToolsConfig(t)
	cfg.Model = model
	var events []Event
	cfg.OnEvent = func(_ context.Context, e Event) { events = append(events, e) }
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	res, err := a.Step(context.Background(), "check the diff")
	if err != nil {
		t.Fatal(err)
	}
	if res.Assistant != "Done: the diff is clean." || len(model.requests) != 2 {
		t.Fatalf("answer %q after %d requests", res.Assistant, len(model.requests))
	}
	last := model.requests[1].Messages
	if note := last[len(last)-1]; note.Role != "user" || !strings.Contains(note.Content, "copied a runtime summary") {
		t.Fatalf("the second request carries no note: %+v", note)
	}
	for _, e := range events {
		if e.Kind == KindAssistantEnd && session.LooksLikeCardEcho(e.Text) {
			t.Fatal("the copied card was reported as an answer")
		}
	}

	// A second copy ends the turn as it is: no loop.
	model = newQueueModel(scriptedReply{msg: finalMsg(echoedCard)}, scriptedReply{msg: finalMsg(echoedCard)})
	a.SetModel(model)
	if _, err := a.Step(context.Background(), "again"); err != nil || len(model.requests) != 2 {
		t.Fatalf("err %v after %d requests", err, len(model.requests))
	}
}
