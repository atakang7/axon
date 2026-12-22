package voice

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/fleet"
)

// The brain must hear the real reason a start failed, so it can say so.
func TestFailedStartReachesTheBrain(t *testing.T) {
	mgr := control.NewManager("pc", func(context.Context, control.SpawnSpec, string) (control.WorkerHandle, error) {
		return nil, errors.New("disk full")
	})
	defer mgr.Stop(context.Background(), "all")
	heard := ""
	model := &scriptedStreamModel{fn: func(msgs []ChatMessage, say func(string)) ChatMessage {
		if last := msgs[len(msgs)-1]; last.Role == "tool" {
			heard = last.Content
			say("It didn't start.")
			return ChatMessage{Role: "assistant", Content: "It didn't start."}
		}
		call := ToolCall{ID: "1", Type: "function"}
		call.Function.Name, call.Function.Arguments = "fleet_agents", `{"action":"spawn","prompt":"build a site"}`
		return ChatMessage{Role: "assistant", ToolCalls: []ToolCall{call}}
	}}
	b := &Brain{Model: model, Fleet: &fleet.Coordinator{Local: mgr}}
	res, err := b.HandleStream(context.Background(), "build me a site", nil, nil)
	if err != nil || !strings.Contains(heard, "disk full") || res.Spoken != "It didn't start." {
		t.Fatalf("heard %q, said %+v, %v", heard, res, err)
	}
}

// "Make this blue" is a whole sentence: Axon knows what the user sees.
func TestThisMeansWhatIsInFrontOfTheUser(t *testing.T) {
	sys := ""
	b := &Brain{InFront: func() Front {
		return Front{Title: "style.css - shop", Project: control.Project{Name: "shop", Path: "/code/shop"}}
	}, Model: &scriptedStreamModel{fn: func(msgs []ChatMessage, say func(string)) ChatMessage {
		sys = msgs[0].Content
		return ChatMessage{Role: "assistant", Content: "Sure."}
	}}}
	ask := func() string {
		if _, err := b.HandleStream(context.Background(), "make this blue", func(string) {}, nil); err != nil {
			t.Fatal(err)
		}
		return sys
	}
	if !strings.Contains(ask(), `"style.css - shop"`) || !strings.Contains(sys, "/code/shop") {
		t.Errorf("the window in front is not known: %s", sys)
	}
	b.Where = "They are writing from their phone."
	if got := ask(); strings.Contains(got, "in front of the user when") || !strings.Contains(got, "they left in front") || !strings.Contains(got, "/code/shop") {
		t.Errorf("away, it is what they left there, not what they see: %s", got)
	}
}
