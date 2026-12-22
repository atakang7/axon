package voice

import (
	"context"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/feedback"
	"github.com/atakang7/axon/v2/internal/fleet"
)

const asks = "The shop stopped. Shall I try again?"

type heardWords []feedback.Words

func (h *heardWords) Say(_ context.Context, w feedback.Words) (feedback.Receipt, error) {
	if w.Asked == "" {
		panic("a yes to nothing would go to whatever is in front of the user")
	}
	if w.Asked != asks { // only what work asked can be answered there
		return feedback.Receipt{}, &feedback.UnclearError{}
	}
	*h = append(*h, w)
	return feedback.Receipt{Line: "On it."}, nil
}

// A bare yes goes straight to the work only while Axon's question is the last
// one and the user said nothing since. Any other yes means something the model must work out.
func TestAYesIsOnlyForWhatAxonAskedLast(t *testing.T) {
	for name, c := range map[string]struct {
		talk   [][2]string
		said   string
		direct bool
	}{
		"right after the question":     {[][2]string{{"Axon Voice", asks}}, "yes", true},
		"after they changed the topic": {[][2]string{{"Axon Voice", asks}, {"User", "is it raining?"}}, "yes", false},
		"after a chat since":           {[][2]string{{"Axon Voice", asks}, {"User", "is it raining?"}, {"Axon Voice", "No. Want the forecast?"}}, "yes", false},
		"news came in since":           {[][2]string{{"Axon Voice", asks}, {"Axon Voice", "Your tea is ready."}}, "yes", true},
		"another question since":       {[][2]string{{"Axon Voice", asks}, {"Axon Voice", "Want the forecast?"}}, "yes", false},
		"more than a yes":              {[][2]string{{"Axon Voice", asks}}, "yes but in blue", false},
		"nothing said before":          {nil, "yes", false},
	} {
		thought := false
		heard := &heardWords{}
		mem := testMemory(t)
		for _, l := range c.talk {
			mem.Record(time.Now(), l[0], l[1])
		}
		b := &Brain{Memory: mem, Fleet: &fleet.Coordinator{Feedback: heard}, Model: &scriptedStreamModel{fn: func([]ChatMessage, func(string)) ChatMessage {
			thought = true
			return ChatMessage{Role: "assistant", Content: "Okay."}
		}}}
		if _, err := b.HandleStream(context.Background(), c.said, nil, nil); err != nil {
			t.Fatal(err)
		}
		if (len(*heard) == 1) != c.direct || thought == c.direct {
			t.Errorf("%s: straight to the work %v, model asked %v", name, *heard, thought)
		}
	}
}
